// Package forgejo downloads what a release needs from a Forgejo (or Gitea)
// server: the assets of a published release and the package.json of its tag.
package forgejo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// maxAsset caps the size of one downloaded file.
const maxAsset = 200 << 20

var (
	repoName  = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	assetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// Options select the release to download.
type Options struct {
	Server     string // e.g. https://git.example.org
	Repo       string // owner/name
	Tag        string
	Token      string // API token, may be empty for public repositories
	Asset      string // name of the ZIP asset; needed only if the choice is not clear
	PreRelease bool   // also accept a release marked as pre-release
	Out        string // directory the files are written to
	// TagSigners lists SSH public keys (authorized_keys format). If it is not
	// empty, the tag must be annotated and signed by one of them.
	TagSigners []string
}

// Source says where an archive was downloaded from. Fetch writes it as
// source.json next to the archive.
type Source struct {
	URL  string `json:"url"`
	Repo string `json:"repo"`
	Tag  string `json:"tag"`
	// Commit and Signer are set when the signature of the tag was checked:
	// the commit the signed tag points to, and the fingerprint of the key.
	Commit string `json:"commit,omitempty"`
	Signer string `json:"tag_signer,omitempty"`
}

// Result is what Fetch downloaded.
type Result struct {
	Files  []File
	Commit string // empty when the tag signature was not checked
	Signer string
}

// File is one downloaded file.
type File struct {
	Name   string
	Size   int64
	SHA256 string
}

// pickZip chooses the archive to publish among the ZIP assets of a release:
// the one named by asset, else the only one, else the only one whose name
// starts with pkg_ (a package released together with its single extensions).
func pickZip(names []string, asset string) (string, error) {
	sort.Strings(names)
	list := strings.Join(names, ", ")
	if asset != "" {
		for _, n := range names {
			if n == asset {
				return n, nil
			}
		}
		return "", fmt.Errorf("the release has no ZIP asset %q (it has: %s)", asset, list)
	}
	if len(names) == 1 {
		return names[0], nil
	}
	var pkgs []string
	for _, n := range names {
		if strings.HasPrefix(n, "pkg_") {
			pkgs = append(pkgs, n)
		}
	}
	if len(pkgs) == 1 {
		return pkgs[0], nil
	}
	if len(names) == 0 {
		return "", fmt.Errorf("the release has no ZIP asset")
	}
	return "", fmt.Errorf("the release has %d ZIP assets and no single pkg_ archive; name one with -asset (%s)", len(names), list)
}

// Fetch downloads one ZIP asset (see pickZip), changelog.xml if the release has one,
// and package.json as of the tag. Drafts are refused: only what was published
// on the server can be released. The token is sent to Server only.
//
// With TagSigners the signature of the tag is checked first (see VerifyTag),
// and package.json is read at the signed commit instead of at the tag name.
func Fetch(o Options) (Result, error) {
	files, commit, signer, err := fetch(o)
	return Result{Files: files, Commit: commit, Signer: signer}, err
}

func fetch(o Options) (files []File, commit, signer string, err error) {
	fail := func(err error) ([]File, string, string, error) { return nil, "", "", err }
	signers, err := ParseSigners(o.TagSigners)
	if err != nil {
		return fail(err)
	}
	base, err := url.Parse(strings.TrimRight(o.Server, "/"))
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return fail(fmt.Errorf("server must be an https:// address"))
	}
	if !repoName.MatchString(o.Repo) {
		return fail(fmt.Errorf("source must be given as owner/name"))
	}
	client := &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Host != base.Host || req.URL.Scheme != "https" {
			return fmt.Errorf("refusing redirect to %s", req.URL.Host)
		}
		return nil
	}}
	get := func(u string) (*http.Response, error) {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host != base.Host || parsed.Scheme != "https" {
			return nil, fmt.Errorf("refusing to download from %q: not on %s", u, base.Host)
		}
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		if o.Token != "" {
			req.Header.Set("Authorization", "token "+o.Token)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, fmt.Errorf("%s: %s", parsed.Path, res.Status)
		}
		return res, nil
	}
	api := base.String() + "/api/v1/repos/" + o.Repo

	res, err := get(api + "/releases/tags/" + url.PathEscape(o.Tag))
	if err != nil {
		return fail(err)
	}
	var rel struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		PreRelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&rel)
	res.Body.Close()
	if err != nil {
		return fail(fmt.Errorf("release %s: %w", o.Tag, err))
	}
	switch {
	case rel.TagName != o.Tag:
		return fail(fmt.Errorf("asked for tag %q, server answered with %q", o.Tag, rel.TagName))
	case rel.Draft:
		return fail(fmt.Errorf("release %s is a draft; publish it on the server first", o.Tag))
	case rel.PreRelease && !o.PreRelease:
		return fail(fmt.Errorf("release %s is marked as pre-release; pass -prerelease to accept it", o.Tag))
	}
	want := map[string]string{} // file name -> address
	zips := map[string]string{}
	var names []string
	for _, a := range rel.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".zip") {
			zips[a.Name] = a.URL
			names = append(names, a.Name)
		} else if a.Name == "changelog.xml" {
			want[a.Name] = a.URL
		}
	}
	chosen, err := pickZip(names, o.Asset)
	if err != nil {
		return fail(fmt.Errorf("release %s: %w", o.Tag, err))
	}
	if !assetName.MatchString(chosen) {
		return fail(fmt.Errorf("asset name %q is not accepted", chosen))
	}
	want[chosen] = zips[chosen]

	ref := o.Tag
	if len(signers) > 0 {
		var tag struct {
			ID     string `json:"id"`
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
		}
		if err := getJSON(get, api+"/tags/"+url.PathEscape(o.Tag), &tag); err != nil {
			return fail(err)
		}
		if !commitID.MatchString(tag.ID) || tag.ID == tag.Commit.SHA {
			return fail(fmt.Errorf("tag %s is not an annotated tag, so it carries no signature", o.Tag))
		}
		var object struct {
			Verification struct {
				Payload   string `json:"payload"`
				Signature string `json:"signature"`
			} `json:"verification"`
		}
		if err := getJSON(get, api+"/git/tags/"+tag.ID, &object); err != nil {
			return fail(err)
		}
		// The server's own verdict is ignored: the signature is checked here.
		commit, signer, err = VerifyTag(object.Verification.Payload, object.Verification.Signature, signers, o.Tag)
		if err != nil {
			return fail(fmt.Errorf("tag %s: %w", o.Tag, err))
		}
		ref = commit
	}
	want["package.json"] = api + "/raw/package.json?ref=" + url.QueryEscape(ref)

	if err := os.MkdirAll(o.Out, 0o755); err != nil {
		return fail(err)
	}
	if old, _ := filepath.Glob(filepath.Join(o.Out, "*.zip")); len(old) > 1 || (len(old) == 1 && filepath.Base(old[0]) != chosen) {
		return fail(fmt.Errorf("%s already holds another ZIP file; use an empty directory", o.Out))
	}
	for _, name := range []string{"package.json", "changelog.xml"} {
		if u, ok := want[name]; ok {
			f, err := download(get, u, filepath.Join(o.Out, name))
			if err != nil {
				return fail(err)
			}
			files = append(files, f)
			delete(want, name)
		}
	}
	for name, u := range want { // the one ZIP
		f, err := download(get, u, filepath.Join(o.Out, name))
		if err != nil {
			return fail(err)
		}
		files = append(files, f)
		src, _ := json.MarshalIndent(Source{URL: u, Repo: o.Repo, Tag: o.Tag, Commit: commit, Signer: signer}, "", "  ")
		if err := os.WriteFile(filepath.Join(o.Out, "source.json"), append(src, '\n'), 0o644); err != nil {
			return fail(err)
		}
	}
	return files, commit, signer, nil
}

func getJSON(get func(string) (*http.Response, error), u string, into any) error {
	res, err := get(u)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(into)
}

func download(get func(string) (*http.Response, error), u, file string) (File, error) {
	res, err := get(u)
	if err != nil {
		return File{}, err
	}
	defer res.Body.Close()
	out, err := os.Create(file)
	if err != nil {
		return File{}, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(res.Body, maxAsset+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxAsset {
		err = fmt.Errorf("%s is larger than %d MB", filepath.Base(file), maxAsset>>20)
	}
	return File{Name: filepath.Base(file), Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, err
}
