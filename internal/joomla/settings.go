package joomla

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Settings are the release settings of an extension. They live in the
// extension's package.json under config.release, next to the build settings.
type Settings struct {
	// Name and Description are shown in Joomla's update list.
	Name        string `json:"name"`
	Description string `json:"description"`
	// Path is the directory of the extension below the repository's base
	// URL, e.g. "demo-updates/plg_content_demo". updates.xml,
	// changelog.xml and the archives are published there.
	Path string `json:"path"`
	// Joomla lists the supported Joomla versions as prefixes: "4.4", "5", "6".
	Joomla []string `json:"joomla"`
	// PHPMinimum is the lowest PHP version, e.g. "8.1".
	PHPMinimum    string `json:"php_minimum"`
	InfoURL       string `json:"infourl"`
	Maintainer    string `json:"maintainer"`
	MaintainerURL string `json:"maintainerurl"`
}

var (
	joomlaPrefix = regexp.MustCompile(`^[1-9][0-9]*(\.[0-9]+){0,2}$`)
	phpVersion   = regexp.MustCompile(`^[1-9][0-9]*\.[0-9]+(\.[0-9]+)?$`)
)

// ReadSettings reads config.release from a package.json. It also returns the
// "version" of the package.json, which may be empty.
func ReadSettings(packageJSON []byte) (Settings, string, error) {
	var file struct {
		Version string `json:"version"`
		Config  struct {
			Release *Settings `json:"release"`
		} `json:"config"`
	}
	if err := json.Unmarshal(packageJSON, &file); err != nil {
		return Settings{}, "", fmt.Errorf("package.json: %w", err)
	}
	if file.Config.Release == nil {
		return Settings{}, "", fmt.Errorf("package.json has no config.release")
	}
	s := *file.Config.Release
	s.Path = strings.Trim(s.Path, "/")
	missing := []string{}
	for name, v := range map[string]string{"name": s.Name, "path": s.Path, "php_minimum": s.PHPMinimum} {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, name)
		}
	}
	if len(s.Joomla) == 0 {
		missing = append(missing, "joomla")
	}
	if len(missing) > 0 {
		return s, "", fmt.Errorf("config.release: missing %s", strings.Join(missing, ", "))
	}
	for _, j := range s.Joomla {
		if !joomlaPrefix.MatchString(j) {
			return s, "", fmt.Errorf("config.release.joomla: %q is not a version prefix such as 4.4, 5 or 6", j)
		}
	}
	if !phpVersion.MatchString(s.PHPMinimum) {
		return s, "", fmt.Errorf("config.release.php_minimum: %q is not a PHP version such as 8.1", s.PHPMinimum)
	}
	for name, v := range map[string]string{"name": s.Name, "description": s.Description, "infourl": s.InfoURL,
		"maintainer": s.Maintainer, "maintainerurl": s.MaintainerURL} {
		for _, c := range v {
			if c < 0x20 || c > 0x7e {
				return s, "", fmt.Errorf("config.release.%s: only printable ASCII is allowed (php-tuf cannot verify other characters in signed data)", name)
			}
		}
	}
	return s, file.Version, nil
}

// Majors returns the Joomla major versions of the supported prefixes.
func (s Settings) Majors() []string {
	var out []string
	seen := map[string]bool{}
	for _, j := range s.Joomla {
		major, _, _ := strings.Cut(j, ".")
		if !seen[major] {
			seen[major] = true
			out = append(out, major)
		}
	}
	return out
}
