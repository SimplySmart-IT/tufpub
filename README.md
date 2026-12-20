# tufpub (working name)

> **Status: proof of concept, not production-ready.** Commands, file layout and
> configuration can change without notice. Do not use it to sign releases that
> real sites depend on.

`tufpub` maintains a [TUF](https://theupdateframework.io/) repository for Joomla
extension updates. It writes metadata that the php-tuf version bundled in
Joomla (1.0.3, Joomla 5.1 and later) accepts.

## What works today

| Command | Purpose |
|---|---|
| `keygen <name>` | create an ed25519 key pair (`<name>.key`, `<name>.pub`) |
| `init` | write root metadata for a new repository |
| `root` | write the next root version: replace the keys of a role, change the threshold, renew the expiry |
| `root-sign` | add one more signature to the newest root, for root keys held by different people |
| `targets` | add or remove targets and sign the next targets version; applies the retention mode |
| `snapshot` | sign the next snapshot version |
| `timestamp` | sign `timestamp.json`; also the daily refresh |
| `list` | list the target paths |
| `status` | version and expiry of every role; exits 1 if root is incomplete, a role is missing or expired |

Private keys are read from a file, or from standard input with `-key -`.

A repository is one directory (`-repo`); the tool has no built-in host or
project, so several repositories can live side by side. An optional
`tufpub.json` in that directory sets the lifetimes:

```json
{
  "expiry_days": {"root": 365, "targets": 180, "snapshot": 14, "timestamp": 7},
  "retention": "all"
}
```

### Signed attributes of a target

`targets -custom '<path>={...}'` stores attributes in the signed metadata. The
tool understands `type`, `element`, `folder`, `client`, `version`, `joomla`
(supported Joomla major versions) and sets `archived` itself. Other attributes
are kept as they are. `version` must be `MAJOR.MINOR.PATCH`,
optionally followed by `alpha`, `beta` or `rc` and a number, separated by `-`
or `.`: `1.0.0-rc1`, `1.0.0-rc.1` and `1.0.0.rc1` are accepted and mean the
same version. Other forms (`1.0`, `1.0.0.1`, `v1.0.0`, `1.0.0-dev`,
`1.0.0+build`) are rejected, so that the tool and Joomla always order versions
the same way.

### Old versions: the retention mode

What happens to versions that a newer one has superseded is a setting, not a
fixed rule. It can be changed at any time.

| Mode | Superseded versions | Use it when |
|---|---|---|
| `all` (default) | stay in the metadata as normal targets | you do not want the tool to judge versions at all |
| `archive` | stay in the metadata and get `"archived": true` in their signed attributes | you offer old versions for download, but they must not be installed as an update |
| `prune` | are removed from the metadata | you do not offer old versions; keeps `targets.json` small |

A version is **current**, not superseded, if it is the newest stable version of
its extension, or the newest stable version for one of the Joomla majors it
supports, or a pre-release that is newer than every stable version. Targets
without `element` and `version` (such as `updates.xml`) are never touched.

Where to set it:

- `"retention": "archive"` in `tufpub.json` sets the default for the repository.
- `targets -retention <mode>` overrides it for one run.
- `targets -retention <mode>` without `-add` or `-remove` only re-signs the
  targets with that mode. This is how you switch.

What switching does:

| From → to | Effect on the next `targets` run |
|---|---|
| `all` → `archive` | superseded versions are marked |
| `archive` → `all` | all marks are removed |
| `all` or `archive` → `prune` | superseded versions are removed |
| `prune` → `all` or `archive` | nothing comes back by itself: removed versions must be added again with `-add`, from the original files |

What the modes mean for security: with `all`, an old version with a known
weakness stays a valid, signed target forever. `archive` keeps it verifiable
but tells clients it is not an update. `prune` withdraws the signature. The
mark is part of the signed metadata, so the update host cannot change it.
Enforcing it is the client's job: a client must refuse an archived target as
an update.

### Releasing an extension

A release takes three commands and one look at the summary:

```sh
# 1. download what was published on Forgejo (token from $FORGEJO_TOKEN, sent to -server only)
tufpub fetch -server https://git.example.org -source owner/extension -tag 2.1.0 -out in

# 2. check, show, confirm, sign
tufpub release -repo repo -zip in/plg_content_demo-2.1.0.zip -package in/package.json \
    -changelog in/changelog.xml -key keys/targets.key

# 3. make it visible
tufpub snapshot -repo repo -key keys/snapshot.key
tufpub timestamp -repo repo -key keys/timestamp.key
```

`fetch` refuses drafts, and pre-releases unless `-prerelease` is given. It expects exactly one ZIP asset.

`release` reads the installation manifest inside the ZIP (type, element, plugin group, client, version) and the
release settings from the extension's `package.json`:

```json
{
  "version": "2.1.0",
  "config": {
    "release": {
      "name": "Demo Plugin",
      "description": "Shown in Joomla's update list",
      "path": "demo-updates/plg_content_demo",
      "joomla": ["4.4", "5", "6"],
      "php_minimum": "8.1",
      "infourl": "https://example.org/demo",
      "maintainer": "Example",
      "maintainerurl": "https://example.org"
    }
  }
}
```

| Setting | Required | Meaning |
|---|---|---|
| `name` | yes | name in Joomla's update list |
| `path` | yes | directory of the extension below `base_url`; holds `updates.xml`, `changelog.xml` and the archives. One directory serves one extension |
| `joomla` | yes | supported Joomla versions as prefixes. `"5"` means every 5.x, `"4.4"` every 4.4.x. Becomes `targetplatform` |
| `php_minimum` | yes | lowest PHP version |
| `description`, `infourl`, `maintainer`, `maintainerurl` | no | copied to `updates.xml` |

All texts must be printable ASCII, because they become signed data. The public address comes from `tufpub.json` in
the repository directory: `{"base_url": "https://updates.example.org"}`. A target `a/b.zip` is served from
`<base_url>/a/b.zip`.

Before anything is signed, `release` prints what would be published: extension, version, newest published version,
platforms, the addresses, and the files added or removed compared with the previous archive. It then asks you to type
the version. `-dry-run` stops after the summary; `-yes` skips the question (needed when the key comes from standard
input). It refuses

- a version that is already published (a published version is never replaced),
- a `package.json` whose version differs from the manifest in the archive,
- a second extension in the same directory, or the same extension under another directory,
- a version that is not in the accepted format.

`updates.xml` is not written by hand and not merged. Everything it says about a version is stored in the signed
attributes of that version's archive, and every command that signs targets (`release`, `withdraw`, `targets`) writes
`updates.xml` again from those attributes. Archived versions are left out. Published files are stored below
`<repo>/targets`, laid out as they must be served.

`changelog.xml` is one continuous document. The file given with `-changelog` must contain an entry for the released
version; `release` adds it to the published changelog, newest version first, and sets `<element>` and `<type>` from
the manifest. Entries of earlier versions are never changed and stay whatever the retention mode is. Other versions
in the given file are added only if they are not published yet, so the first release can bring the whole history.
The published copy in `<repo>/targets` must match its signed hash, otherwise nothing is signed. Unlike the metadata,
the changelog may contain any UTF-8 text.

### Withdrawing a version

```sh
tufpub withdraw -repo repo -key keys/targets.key demo-updates/plg_content_demo/plg_content_demo-2.1.0.zip
tufpub snapshot ... ; tufpub timestamp ...
```

The archive leaves the metadata, `updates.xml` and `changelog.xml` are rewritten without it, and the file is deleted from
`<repo>/targets`. If it was the only version, `updates.xml` stays as an empty list. Sites that already installed the
version keep it; publish a fixed version with a higher number for them. With retention `prune`, files of pruned
versions stay in `<repo>/targets` and have to be deleted by hand.

### Replacing root keys

A client that trusts root version N accepts version N+1 only if it is signed
by the keys of both versions. `root` writes the new version with the
signatures it is given and reports what is missing; each further key holder
runs `root-sign`. `status` fails until both thresholds are met.

Not built yet: preparing a release from a forge, the review step before
signing, uploading to the update host, withdrawing a release in one step
(today: `targets -remove`), encrypted key files.

## Rules the tool enforces for php-tuf

These come from tests against php-tuf 1.0.3, not from the TUF specification:

- Keys are written with `keyid_hash_algorithms`, and signatures use the key ID
  computed over that form. go-tuf v2 would otherwise write an ID php-tuf rejects.
- `timestamp.json` carries the hashes and length of the snapshot, the snapshot
  carries the length of `targets.json`. Without a length php-tuf stops at
  100 000 bytes.
- Metadata is pure ASCII. php-tuf escapes other characters when it rebuilds the
  signed bytes, so any signature over them would fail. Target paths are limited
  to `A-Z a-z 0-9 . _ -` with `/` between segments.
- `consistent_snapshot` is always true, keys are ed25519, expiry times have
  whole seconds.

## Tests

```bash
go test ./...            # unit tests
test/phptuf/run.sh       # end to end: releases, root rotation, pruning; verified with php-tuf (needs Docker)
```
