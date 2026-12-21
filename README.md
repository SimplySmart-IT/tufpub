# TUFpub

TUF publishing tool for Joomla! extensions.

> **Status: proof of concept, not production-ready.** Commands, file layout and
> configuration can change without notice. Do not use it to sign releases that
> real sites depend on.

TUFpub maintains a [TUF](https://theupdateframework.io/) repository for Joomla!
extension updates. It writes metadata that the php-tuf version bundled in
Joomla (1.0.3, Joomla 5.1 and later) accepts. Its command is `tufpub`. To install it, see
[Installing](#installing).

**An independent project.** This tool is not affiliated with or endorsed by the Joomla! Project or Open Source
Matters, Inc., nor by The Update Framework, the CNCF or the Linux Foundation. Joomla!® is a trademark of Open
Source Matters, Inc. Both names are used here only to say what the tool works with.

**Tested on Linux only.** The tool, its scripts and this documentation have been tried on Linux. The build script
also produces macOS binaries, but nobody has run them yet. Native Windows is not supported and not planned: the
tool expects a Unix system (terminal, paths, a file system in memory for keys). On Windows, use it inside WSL 2
with Docker, as on Linux; that has not been tried yet either. Reports and corrections from macOS or WSL are very
welcome.

## Another approach: TUF_ED

[TUF_ED](https://it-solutions.schultz.ch/en/tuf-for-extensions/user-guide) by Schultz IT Solutions also signs Joomla
extension updates with TUF. It is not a competitor to this tool but a different way to the same goal, and it may
well suit you better:

| | TUF_ED | TUFpub |
|---|---|---|
| Where it runs | inside a Joomla site | on the developer's machine, as a command line tool with a terminal interface (TUI) |
| What you work with | the Joomla backend | a terminal, Git, and optionally a KeePassXC database for the keys |

If you would rather manage releases in Joomla than in a terminal, look at TUF_ED first. TUFpub is for setups
where releases are built by a Git forge (Forgejo, Gitea), taken from there as release assets with a signed tag,
and published as static files on any web host, SFTP account or S3 storage.

## What works today

| Command | Purpose |
|---|---|
| `ui`, or no command | terminal interface (TUI), called the menu in this document: state of the repository and the commands below; see [The menu](#the-menu) |
| `setup` | new repository in one step: all keys and the root metadata |
| `publish` | release in one step: fetch, check, confirm, sign targets, snapshot and timestamp |
| `keygen <name>` | create an ed25519 key pair (`<name>.key`, `<name>.pub`); the private key is encrypted with a passphrase |
| `passwd <file>` | change the passphrase of a private key file |
| `init` | write root metadata for a new repository |
| `root` | write the next root version: replace the keys of a role, change the threshold, renew the expiry |
| `root-sign` | add one more signature to the newest root, for root keys held by different people |
| `fetch`, `release`, `withdraw`, `changelog` | publish an extension release, take one back, correct the changelog; see below |
| `targets` | add or remove targets and sign the next targets version; applies the retention mode |
| `cosign`, `join`, `signers` | several people sign a release; see [Several signers](#several-signers) |
| `deploy` | transfer the repository to the update host, an S3 storage or both; see [Transferring to the update host](#transferring-to-the-update-host) |
| `renew` | sign snapshot and timestamp again in one step |
| `snapshot` | sign the next snapshot version |
| `timestamp` | sign `timestamp.json`; also the daily refresh |
| `list` | list the target paths |
| `verify` | check every signature from the first root on, the way a Joomla site does; see [What is checked before anything is signed](#what-is-checked-before-anything-is-signed) |
| `status` | version and expiry of every role; exits 1 if a signature does not verify, root is incomplete, a role is missing, a step behind or expired |

Private keys are read from a file, or from standard input with `-key -`.

### The menu

`tufpub` without a command opens a full-screen terminal interface (TUI), the menu, for the repository in the
current directory (`tufpub ui -repo <dir>` for another one):

![The menu: state of the repository above, the steps of a release and the other commands below](docs/menu.svg)

A command runs inside the menu, here "Publish a release" as a dry run: what was downloaded, what the release
contains, and what would be published. Nothing is signed until you confirm.

![A dry run of "Publish a release" in the menu: downloaded files, the release, what would be published](docs/menu-command.svg)

The same as text:

```
TUFpub  ·  signed updates for Joomla extensions

Update host  Directory  /home/me/updates.example.org
             Address    https://updates.example.org
             Transfer   KeePassXC entry tufpub/update-host
Signing      Keys       KeePassXC entry tufpub/updates.example.org
Forgejo      Server     https://git.example.org
             API token  KeePassXC entry tufpub/forgejo

Metadata     root       v1     364 days left
             targets    v7     171 days left  12 files, 2 extensions
             snapshot   v7     171 days left
             timestamp  v212   6 days left

Release      › 1  Publish a release  download a published release, check it, confirm, sign
               2  Add my signature
               3  Transfer to the update host

Maintenance       Renew snapshot and timestamp
                  Correct a changelog
                  Withdraw an archive
                  Check the signatures
                  Published files

Setup             Repository and keys
                  Settings of this repository
```

The upper half shows the state, the lower half what can be done; both are grouped, with the heading in front of
the first line of its group.

- **Release** lists the steps of a release in their order. After a step that signed something, the menu moves
  on to the transfer and says so. "Add my signature" is the step of a further signer, see
  [Several signers](#several-signers); who works alone goes from 1 to 3.
- **Metadata** shows when each role expires: yellow in the last fifth of its lifetime, red once expired. What
  needs attention is repeated as a line starting with `!`, with what to do about it.
- **In a directory without metadata** the menu shows the first steps instead, numbered: where the keys are kept
  ("Repository and keys"), `setup`, and the settings.
- **In a terminal with fewer than 32 lines** the blank lines and the settings that are fine are left out.

**Commands run inside the menu.** The menu signs nothing itself. It asks for the values a command needs
(repository and tag of a release, the archive to withdraw, ...) and runs that command in a pane of its own.

- The output appears in the pane, and what you type goes to the command. Passphrase prompts, the summary of a
  release and the confirmation by typing the version are the same as on the command line, and a password stays
  hidden while you type it.
- `Ctrl+C` stops the command, not the menu. `PgUp`/`PgDn` scroll through longer output. `Enter` returns to the
  menu when the command has ended.
- Withdrawing asks once more in the menu, because `withdraw` itself does not.
- Where the keys come from is taken from `-keys`, `-keepass-db` and `-keepass-entry` or their environment
  variables, as for every command.
- The pane is a pseudo-terminal, so it needs Linux or macOS. It shows plain text; none of the `tufpub` commands
  draws a screen of its own.

**Dialogs.** Forms, lists and questions open as a dialog in the middle of the screen.

- Every field has its label and, on the line below, its value: `–` while an optional field is empty, and
  "needed" next to the label of one that has to be filled in.
- The field you are in is highlighted; what belongs into it is explained at a fixed place below the fields.
- A value longer than the dialog scrolls sideways while you type; a form longer than the terminal scrolls with
  the field you are in.
- In a field that takes a path, `Tab` completes what you typed as a shell does. In "Publish a release", `Tab`
  in the empty repository field goes through the Forgejo repositories releases were published from before.

| Key in a text field | Does |
|---|---|
| `←` `→` | move the cursor |
| `Home` `End`, or `Ctrl+A` `Ctrl+E` | jump to the start, the end |
| `Backspace` `Delete` | remove one character |
| `Ctrl+W` | remove the word before the cursor |
| `Ctrl+U` `Ctrl+K` | remove everything before, after the cursor |

Pasted text is inserted at the cursor.

**Settings of the repository.** "Settings of this repository" (`e`) edits the update address (`base_url`) and
the Forgejo server (`server`) in `tufpub.json`. Everything else in that file stays as it is. The file belongs to
the repository: commit it. In a directory that holds no repository yet, the menu asks before it creates the
file, so that none is left behind where the menu was started by mistake.

**Several repositories, and their keys.** "Repository and keys" (`s`) lists the repositories opened before, in
three groups:

- **Open now**: the repository of the menu. `Enter` on "Keys, KeePassXC and API token" opens the dialog with its
  settings.
- **Switch to**: the others, the one used last first. `Enter` opens one with the settings remembered for it,
  `x` takes one off the list (nothing is deleted in that directory).
- **New**: the same dialog, empty, for a repository that is not in the list yet.

The dialog holds the keys directory, the KeePassXC database with the entries for the keys, for the API token
and for the transfer, and a field to type a token that is not kept in KeePassXC.

- The menu remembers these settings per directory in `~/.config/tufpub/repositories.json`: paths and names of
  entries, never a key or a passphrase.
- A typed token stays in the memory of the menu until you leave it or open another repository, and is handed
  to the commands through their environment. It is never written to a file and never shown.
- Commands started from the menu get the settings of the repository shown, not those of the environment the
  menu was started in.
- `tufpub` started in a known directory without key settings in the environment uses the remembered ones.

| Key in the menu | Does |
|---|---|
| `↑` `↓`, `Enter`, `Esc` | choose, run, go back |
| `e` | settings of the repository |
| `s` | repository and keys |
| `r` | reload the state |
| `T` | switch between the two color themes |
| `q` | quit |

The menu starts with the theme `classic`, the blue-green one, and remembers what you choose; `TUFPUB_THEME=purple`
or `classic` wins over that.

### What is checked before anything is signed

The metadata in the repository is not trusted because it lies there. Before a command signs anything, and
before `status` reports, `tufpub` checks the files the way a Joomla site will:

1. the root versions from `1.root.json` to the newest: each has to be signed by its own keys and by the keys of
   the version before it;
2. the newest targets, snapshot and timestamp against the keys the newest root names for them, with as many
   signatures as it asks for;
3. that the content of every file is still what was signed. A file that was edited afterwards, for example a
   target added by hand, no longer matches its signature.

If a check fails the command stops, names the file, and signs nothing. There is no option to skip this: the way
out is to go back to the last state that verifies (`git log`, `git diff`, `git checkout`). Without the check,
whoever can write to the repository could add an entry and wait for your next release to sign it.

`tufpub verify` runs the same check on its own and changes nothing. With `-publishable` it also fails when the
repository is not complete: a role is missing, waits for a further signer, or the snapshot or timestamp is a
step behind the targets. In the menu it is "Check the signatures".

After signing, `release`, `withdraw`, `changelog` and `targets` list under "Signed list of files" everything
the new targets version adds, changes or removes compared with the one before, over all extensions and not only
the one you worked on. Read it: it is exactly what you just put your signature under.

**The trusted root.** All of this starts at `metadata/1.root.json`, and that file lies in the repository too.
Somebody who can replace every file could put a complete repository made with other keys in its place, and it
would verify in itself. So `tufpub` remembers, outside of the repository, which first root a repository has:

- The first time it works with a repository on a machine it stores the sha256 of `1.root.json` in
  `~/.config/tufpub/roots.json`, under the directory of the repository, and says so once. For a repository you
  create with `setup` that is the root you just made. For one you cloned, compare the hash `tufpub verify`
  prints with the one a person who already works with it sees.
- From then on the repository is refused, for signing, `status` and `verify` alike, if `1.root.json` is another
  file. New root versions (`root`, `root-sign`) do not change this hash: they add `2.root.json` and so on, and
  are checked as a chain.
- A workflow has no memory of earlier runs. It gets the hash from the variable `TUFPUB_ROOT_SHA256` (or
  `verify -root-sha256`). Where `CI` is set, as on Forgejo and GitHub runners, `tufpub` never decides by itself
  and stops when the variable is missing.
- If you really start over with a new first root, or move the repository to another directory:
  `tufpub verify -trust-root` shows the old and the new hash and asks you to type the start of the new one.
- The container keeps `~/.config/tufpub` of your machine, so it remembers the same roots.

What the check cannot do: it does not protect against somebody who holds one of your keys, and what a workflow
is told to trust can be changed by whoever administers the repository on the server. The full protection is the
check on the machine that signs, and later the same check on the Joomla site.

### Private keys

The keys can live in a KeePassXC database, which is the short and recommended way described first, or as
encrypted files in a directory: see [Without KeePassXC: a keys directory](#without-keepassxc-a-keys-directory).

#### With KeePassXC

One command sets everything up, and `tufpub` does the rest:

```sh
tufpub setup -repo . -keepass-db ~/Passwords.kdbx -keepass-entry tufpub/<repository name>
```

or, in the menu, "Repository and keys" and then "Set up this repository". `setup`

- offers to create the database if the file does not exist yet (you confirm and choose its master password),
- creates the entry with a generated passphrase,
- creates the four keys and stores them as attachments of the entry,
- writes the root metadata.

From then on every command that signs asks for one thing only: the master password of the database, once. No key
file lies on a disk; nothing has to be copied, exported or remembered besides that password. The menu remembers
database and entry per repository. For single commands, set them once in `~/.bashrc` or `~/.zshrc` instead of
repeating the options:

```sh
export TUFPUB_KEEPASS_DB=~/Passwords.kdbx
export TUFPUB_KEEPASS_ENTRY=tufpub/<repository name>
```

Two things remain yours:

- **Back up the database**, and protect it with a strong master password: whoever opens it holds the keys and
  their passphrase.
- **Give the timestamp key to the scheduled job**, once. `setup` prints the command that shows it; its output
  becomes the secret of the workflow:

  ```sh
  keepassxc-cli attachment-export --stdout "$TUFPUB_KEEPASS_DB" "$TUFPUB_KEEPASS_ENTRY" timestamp.key
  ```

That is all a normal setup needs. Options for special cases:

- `TUFPUB_KEEPASS_OPTIONS="--key-file /path/to/file"` for a database that needs more than its password. Such a
  database has to be created in KeePassXC itself; `setup` only creates one protected by a master password.
- `TUFPUB_KEEPASS_TOKEN_ENTRY=forgejo/read-token`: the API token of the Forgejo server is the password of that
  entry of the same database.
- `setup` refuses an entry that exists already. The master password is handed to `keepassxc-cli` on standard
  input, never on a command line. While `setup` runs, the new keys lie in memory (`/dev/shm`), not on a disk.
- A key that should not live in the database, such as the root key of a repository others rely on, can have its
  own passphrase and place: name it with `-key` or `-sign`, and its passphrase is asked on the terminal.

#### Without KeePassXC: a keys directory

`-keys <dir>` (or `TUFPUB_KEYS`) keeps the key files, encrypted with a passphrase you type for every signature,
in a directory outside of every repository. It can also be combined with KeePassXC:

```sh
export TUFPUB_KEYS=~/.local/share/tufpub/<repository name>
tufpub setup -repo . -keys "$TUFPUB_KEYS"
```

| | Keys | You get |
|---|---|---|
| KeePassXC alone | only in the entry | no key file on disk at all |
| KeePassXC and a keys directory | encrypted in the directory, a copy in the entry as backup | signing also works when the database is not at hand, with the passphrase typed |
| a keys directory alone | encrypted in the directory | no KeePassXC needed; you type the passphrase for every signature and keep it somewhere yourself |

The directory is readable by you alone (mode 700, key files 600), so it is as safe as your user account: a
program running under your account can read it, and so can anyone with the disk if it is not encrypted. The
passphrase is what makes a copied file useless. So:

- use a long, random passphrase that is not stored next to the keys;
- turn on disk encryption on the machine;
- keep `root.key` on a separate medium: it is needed once a year and when keys change.

Two things to do by hand with a keys directory:

- **Timestamp key.** `timestamp.key` is written unencrypted for the scheduled job. Once its content is stored as
  that job's secret, encrypt the local copy: `tufpub passwd "$TUFPUB_KEYS/timestamp.key"`. It is still needed
  locally, because every release signs a new timestamp.
- **Restore on a new machine** from a KeePassXC entry: export each attachment, then set the rights.

  ```sh
  keepassxc-cli attachment-export "$TUFPUB_KEEPASS_DB" "$TUFPUB_KEEPASS_ENTRY" root.key "$TUFPUB_KEYS/root.key"   # and so on
  chmod 700 "$TUFPUB_KEYS"; chmod 600 "$TUFPUB_KEYS"/*.key
  ```

#### Details

**Step by step.**

| Command | Does |
|---|---|
| `keygen`, `init` | what `setup` does, one key and one step at a time, for example when the root key is created on another machine |
| `keygen -plain` | writes a key without passphrase, for a key that a scheduled job takes from a secret store; delete the file once the secret is stored |
| `passwd`, `passwd -plain` | changes the passphrase of a key file, or removes it |

**How key files are protected.**

- Argon2id derives the key from the passphrase, XChaCha20-Poly1305 encrypts the private key.
- A passphrase is read from the terminal only, never from standard input, an argument or the environment, so it
  ends up in no shell history or process list. The confirmation of a release is asked there too.
- The encryption protects a file that is copied or lands in a backup. It does not protect against someone who
  watches the terminal.
- A forgotten passphrase cannot be recovered. For a root key that means replacing it with the other root keys.

**How long a passphrase has to be** is a setting of the repository, in `tufpub.json`. These are the defaults:

```json
{ "min_passphrase": 12, "min_master_password": 8 }
```

- `min_passphrase` applies to passphrases of key files.
- `min_master_password` applies to the master password of a database that `setup` creates; below 12 a note
  reminds you of what it protects.
- Lengths are counted in characters; neither can be set below 8. Passphrases and databases that exist already
  are never checked.

### Signed attributes of a target

`targets -custom '<path>={...}'` stores attributes in the signed metadata.

- The tool understands `type`, `element`, `folder`, `client`, `version` and `joomla` (supported Joomla major
  versions), and sets `archived` itself. Other attributes are kept as they are.
- `version` must be `MAJOR.MINOR.PATCH`, optionally followed by `alpha`, `beta` or `rc` and a number, separated
  by `-` or `.`: `1.0.0-rc1`, `1.0.0-rc.1` and `1.0.0.rc1` are accepted and mean the same version.
- Other forms (`1.0`, `1.0.0.1`, `v1.0.0`, `1.0.0-dev`, `1.0.0+build`) are rejected, so that the tool and Joomla
  always order versions the same way.

### Old versions: the retention mode

What happens to versions that a newer one has superseded is a setting, not a
fixed rule. It can be changed at any time.

| Mode | Superseded versions | Use it when |
|---|---|---|
| `all` (default) | stay in the metadata as normal targets | you do not want the tool to judge versions at all |
| `archive` | stay in the metadata and get `"archived": true` in their signed attributes | you offer old versions for download, but they must not be installed as an update |
| `prune` | are removed from the metadata | you do not offer old versions; keeps `targets.json` small |

A version is **current**, not superseded, if it is

- the newest stable version of its extension, or
- the newest stable version for one of the Joomla majors it supports, or
- a pre-release that is newer than every stable version.

Targets without `element` and `version` (such as `updates.xml`) are never touched.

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

What the modes mean for security:

- `all`: an old version with a known weakness stays a valid, signed target forever.
- `archive`: it stays verifiable, but clients are told it is not an update.
- `prune`: its signature is withdrawn.

The mark is part of the signed metadata, so the update host cannot change it. Enforcing it is the client's job:
a client must refuse an archived target as an update.

## What an extension has to provide

The tool works with ordinary Joomla extension packages. Nothing has to be added to the PHP code. These are the
conditions; `release` checks them and says which one is not met.

**The archive**

- An installable ZIP with exactly one installation manifest (`<extension ...>`) in its top level.
- Type `plugin`, `module`, `component`, `package`, `library`, `template` or `file`. A plugin needs the `group`
  attribute, a package `<packagename>`, a library `<libraryname>`.
- `<version>` in the form `MAJOR.MINOR.PATCH`, optionally with `alpha`, `beta` or `rc` and a number
  (see [the rules below](#rules-the-tool-enforces-for-php-tuf)).
- `<updateservers>` names `<base_url>/<path>/updates.xml`, and `<changelogurl>`, if used, names
  `<base_url>/<path>/changelog.xml`. `release` warns if they differ, because installed sites look for updates only
  at the addresses in their manifest.

**The release settings**

- A `package.json` with the section `config.release` ([settings](#releasing-an-extension)) and, if it has a
  `version`, the same version as the manifest.
- Printable ASCII in every text of that section.
- One directory (`path`) per extension. A version, once published, is never published again with other content.

**The changelog (optional)**

- A Joomla `changelog.xml` (`<changelogs><changelog>...`) with an entry for the released version.

**For `fetch` from Forgejo or Gitea**

- A published release (not a draft) whose tag is the version, with the archive as a ZIP asset and, optionally, an
  asset named `changelog.xml`. A release may carry several ZIP assets, for example a package and its single
  extensions; `fetch` then takes the one `pkg_` archive, or the one named with `-asset`.
- `package.json` in the root of the repository at that tag.

**Not supported yet**

- Paid extensions whose download needs a download ID. Everything published is public.
- A client that verifies the signatures inside Joomla. Until that plugin exists, sites use the published
  `updates.xml` like any other update server, protected by Joomla's own hash check only.

### Releasing an extension

One command, with the keys in a directory outside of the repository:

```sh
export TUFPUB_KEYS=~/keys/updates        # or -keys <dir> on every call
tufpub publish -repo repo -source owner/extension -tag 2.1.0
```

`publish` downloads the release, checks it, shows what would be published, asks for the version as confirmation,
and signs targets, snapshot and timestamp. `-dry-run` stops after the summary. It needs two things:

- **The server**: `-server`, or `"server": "https://git.example.org"` in `tufpub.json`.
- **An API token**, sent to that server only: `$FORGEJO_TOKEN`, or, if that is not set, the password of a
  KeePassXC entry named with `-keepass-token <entry>` (or `$TUFPUB_KEEPASS_TOKEN_ENTRY`), for example
  `forgejo/read-token`.

The same in single steps, for example to look at the downloaded files first or to sign the roles on different
machines:

```sh
# 1. download what was published on Forgejo
tufpub fetch -repo repo -server https://git.example.org -source owner/extension -tag 2.1.0 -out in

# 2. check, show, confirm, sign
tufpub release -repo repo -from in -key keys/targets.key

# 3. make it visible
tufpub snapshot -repo repo -key keys/snapshot.key
tufpub timestamp -repo repo -key keys/timestamp.key
```

With `-keys <dir>` or `$TUFPUB_KEYS`, step 3 is not needed: every command that signs targets (`release`,
`withdraw`, `changelog`, `targets`) then signs snapshot and timestamp too, and `-key` can be left out. The
directory holds `root.key`, `targets.key`, `snapshot.key` and `timestamp.key`. Keys that share a passphrase are
opened with one prompt.

What `fetch` does:

- It refuses drafts, and pre-releases unless `-prerelease` is given.
- It downloads one ZIP asset: the only one, or, if a package is released together with its single extensions,
  the only one whose name starts with `pkg_`. `-asset <name>` names it when neither applies or another one is
  wanted.
- It notes in `in/source.json` where the archive came from.
- It refuses to write into a directory that already holds another ZIP.

`release -from in` takes the ZIP, `package.json`, `changelog.xml` and `source.json` from that directory; `-zip`,
`-package` and `-changelog` name the files one by one instead.

#### Checking who created the tag

If `tufpub.json` lists SSH public keys under `tag_signers`, `fetch` downloads nothing unless the tag of the release
is an annotated tag signed by one of them (`git tag -s` with `gpg.format = ssh`):

```json
{
  "tag_signers": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... releases"]
}
```

The entries are the lines of the `.pub` files, as in `authorized_keys`.

- `fetch` checks the signature itself and does not rely on what the server says about it.
- It then reads `package.json` at the signed commit and notes the commit and the fingerprint of the key in
  `source.json`.
- Without `tag_signers` it says that the signature was not checked.
- OpenPGP signatures are not supported.

What this shows, and what it does not:

- **It shows** that the tag with this name was created for this commit by someone who holds one of the keys. A
  release that somebody else attached to a tag of their own is refused.
- **It does not show** anything about the archive, which is built and uploaded after the tag. That
  `package.json` is the one of that commit is still the server's word. The look at the summary of `release`
  stays necessary.

With `-from`, the origin of the archive is recorded in `<repo>/sources.json`. That file is not signed and not
published. It lets a transfer download archives that are not kept in the repository; whatever is downloaded must
match the signed length and hash. Target paths must not start with `metadata/`, which is reserved for the
metadata on the update host.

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
      "joomla": ["5.4", "6"],
      "php_minimum": "8.3",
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
| `joomla` | yes | supported Joomla versions as prefixes. `"6"` means every 6.x, `"5.4"` every 5.4.x. Becomes `targetplatform` |
| `php_minimum` | yes | lowest PHP version |
| `description`, `infourl`, `maintainer`, `maintainerurl` | no | copied to `updates.xml` |

All texts must be printable ASCII, because they become signed data. The public address comes from `tufpub.json` in
the repository directory: `{"base_url": "https://updates.example.org"}`. A target `a/b.zip` is served from
`<base_url>/a/b.zip`.

Before anything is signed, `release` prints what would be published: extension, version, newest published
version, platforms, the addresses, and the files added or removed compared with the previous archive. It then
asks you to type the version. `-dry-run` stops after the summary; `-yes` skips the question (needed when the key
comes from standard input). It refuses

- a version that is already published (a published version is never replaced),
- a `package.json` whose version differs from the manifest in the archive,
- a second extension in the same directory, or the same extension under another directory,
- a version that is not in the accepted format.

**`updates.xml`** is not written by hand and not merged.

- Everything it says about a version is stored in the signed attributes of that version's archive.
- Every command that signs targets (`release`, `withdraw`, `targets`) writes it again from those attributes.
- Archived versions are left out.
- Published files are stored below `<repo>/targets`, laid out as they must be served.

**`changelog.xml`** is one continuous document.

- The file given with `-changelog` must contain an entry for the released version. `release` adds it to the
  published changelog, newest version first, and sets `<element>` and `<type>` from the manifest.
- Entries of earlier versions are never changed and stay whatever the retention mode is.
- Other versions in the given file are added only if they are not published yet, so the first release can bring
  the whole history.
- The published copy in `<repo>/targets` must match its signed hash, otherwise nothing is signed.
- Unlike the metadata, the changelog may contain any UTF-8 text.

### Withdrawing a version

```sh
tufpub withdraw -repo repo -key keys/targets.key demo-updates/plg_content_demo/plg_content_demo-2.1.0.zip
tufpub snapshot ... ; tufpub timestamp ...
```

- The archive leaves the metadata, and `updates.xml` and `changelog.xml` are rewritten without it.
- The file is deleted from `<repo>/targets`.
- If it was the only version, `updates.xml` stays as an empty list.
- Sites that already installed the version keep it; publish a fixed version with a higher number for them.
- With retention `prune`, files of pruned versions stay in `<repo>/targets` and have to be deleted by hand.

### Correcting the changelog

`release` only adds entries; it never changes one that is published. To correct a text, or to add the history of
versions released before this repository existed, edit a copy of the changelog and hand it in:

```sh
cp repo/targets/demo-updates/plg_content_demo/changelog.xml edited.xml    # then edit edited.xml
tufpub changelog -repo repo -path demo-updates/plg_content_demo -file edited.xml -key keys/targets.key
tufpub snapshot ... ; tufpub timestamp ...
```

It shows every entry that is added, changed or removed, and signs after you typed `yes`; `-dry-run` stops after
the summary. `<element>` and `<type>` are set from the published extension. It refuses a file that

- is no Joomla changelog,
- names a version twice,
- drops the entry of a version still published (use `withdraw`),
- adds a version newer than the newest published one.

`-keep-published` leaves every published entry as it is and takes only the missing versions from the file. That is
the way to bring in an older changelog, for example the one served before the switch to this tool: run it once
after the first release, with that old file as `-file`.

Do not edit `changelog.xml` below `<repo>/targets` in place: it is signed, and a file that differs from the signed
one is refused by the next command.

### Transferring to the update host

`tufpub deploy` (in the menu: "Transfer to the update host") puts the repository where Joomla sites fetch it.
It runs no script of the repository: what handles your logins is the tool itself.

1. It checks every signature from the trusted first root on (see
   [What is checked before anything is signed](#what-is-checked-before-anything-is-signed)) and stops if one
   does not hold or the repository is not complete.
2. It downloads archives that are not below `targets/`, from the address `sources.json` names, only from the
   host set as `FORGEJO_HOST`, and keeps a download only if it is the signed file.
3. It checks every file against length and sha256 in the signed list. If one differs, nothing is transferred.
4. It hands the files to [rclone](https://rclone.org): the ZIP files first, then the other files, then the
   metadata, and `timestamp.json` last. Files that were withdrawn are deleted at the destination, in the
   directories of the extensions only, never in their subdirectories and never dot files such as `.htaccess`.

Options and settings:

- `-dry-run` shows what would be transferred and deleted.
- `-metadata-only` transfers `metadata/` alone.
- Without a KeePassXC entry the destination comes from the environment, or from the file `.deploy.env` in the
  repository (not in Git; settings only, nothing in it is executed): `DEPLOY_TARGET` and optionally
  `DEPLOY_TARGET_DOWNLOADS`, written as `user@host:/path` for SFTP or as `remote:path` for a remote of your
  rclone configuration.

**Destination and login in KeePassXC.** `-keepass-deploy <entry>` (or `$TUFPUB_KEEPASS_DEPLOY_ENTRY`, in the menu
"Entry for the transfer") names an entry of the database given with `-keepass-db`. The URL of the entry says what
kind of destination it is.

A host with SFTP, which every account with SSH access offers:

| Field of the entry | Content |
|---|---|
| URL | `sftp://host[:port]/path/to/docroot` (`ssh://…` and `host:/path` mean the same) |
| User name | the user of the login |
| Attachment `ssh_key` | a private SSH key, if the host accepts one (recommended) |
| Password | with `ssh_key`: the passphrase of that key. Without: the password of the login, for hosts that offer user name and password only |
| Attachment `known_hosts` | the host key of the update host, e.g. the output of `ssh-keyscan -p <port> <host>`, compared with the fingerprint your hoster publishes |

With neither key nor password in the entry, the keys of your SSH agent are used; in the container that needs
`TUFPUB_DOCKER_SSH_AGENT=1` (see [Installing](#installing)).

An S3 storage (AWS, MinIO, the object storage of a hoster):

| Field of the entry | Content |
|---|---|
| URL | `s3://host[:port]/bucket` or `s3://host/bucket/folder`; the host is the address of the storage, reached with `https` |
| User name | the access key |
| Password | the secret key |
| Notes, line `region=…` | the region the storage expects. Without the line: `us-east-1`, which MinIO and most self-hosted storages use; other providers name theirs next to the address |
| Notes, line `endpoint=…` | only if the storage is not reached at `https://<host of the URL>`, for example `endpoint=http://localhost:9000` for a test |
| Notes, line `provider=…` | only if rclone needs to know the provider (its names: `AWS`, `Minio`, `Wasabi`, …); `AWS` is set by itself for `*.amazonaws.com` |

**ZIP files to a second destination.** The line `downloads_entry=<name of another entry>` in the notes of the
entry sends the ZIP files to the destination that other entry describes, and everything else (update server
files, changelogs, metadata) to the first. Typical: the files Joomla reads on the update host, the archives of
extensions that are not public in a private bucket. Other lines in the notes are left alone.

```bash
ssh-keygen -t ed25519 -f deploy_key -C "updates deployment"     # asks for a passphrase: the one of the entry
ssh-keyscan -p 22 updates.example.org > known_hosts             # compare before you trust it
keepassxc-cli add -u deploy --url sftp://updates.example.org/var/www/updates -p \
    --notes "downloads_entry=tufpub/bucket" "$TUFPUB_KEEPASS_DB" tufpub/update-host
keepassxc-cli attachment-import "$TUFPUB_KEEPASS_DB" tufpub/update-host ssh_key deploy_key
keepassxc-cli attachment-import "$TUFPUB_KEEPASS_DB" tufpub/update-host known_hosts known_hosts
keepassxc-cli add -u <access key> --url s3://s3.example.org/my-bucket/downloads -p \
    --notes "region=eu-central-1" "$TUFPUB_KEEPASS_DB" tufpub/bucket
```

`-p` asks for the password of the new entry: the passphrase of the key, or the secret key of the storage. The
entries can as well be made in the KeePassXC window. Put `deploy_key.pub` into `~/.ssh/authorized_keys` of the
user on the host, then delete `deploy_key` on your machine: the copy in the database is the one that is used.

**Which key is what.** A transfer uses logins, never a TUF key, and each login should be able to do nothing else:

| Login | Rights it needs | Where it is kept |
|---|---|---|
| SSH key (or password) of the update host | write the document root of the updates; an SFTP-only account without a shell is enough | KeePassXC entry; the key protected by a passphrase, which is the password of the entry |
| S3 access key for writing | on the one bucket or folder: list, read, write and delete objects. Not: create or delete buckets, change policies | KeePassXC entry of its own |
| S3 access key for reading | read objects of the same bucket. This is the key a download portal gets; never give it the writing one | the settings of the portal, not here |

- One key per purpose and per place it is kept in. If one leaks, you replace it in one place: create the new
  key, change the entry, run `tufpub deploy -dry-run`, then remove the old key at the host or the storage.
  Nothing has to be signed again, because these keys sign nothing.
- The keys of the workflows are separate ones, kept as secrets of the repository; its README lists them.
- An SSH key created for the transfer does not belong into `~/.ssh` or an SSH agent. Its only copy is the
  attachment of the entry.

What happens during a transfer:

- The master password is asked once. The settings rclone needs, the SSH key and the host key are written to a
  directory in memory (`/dev/shm`) that only you can read, and removed when the transfer ends, also after
  `Ctrl+C`. With the container, that directory lies inside the container and goes with it.
- No secret appears in a command line or in the environment. In the settings file the secret key of an S3
  storage is plain text, and passwords are in the form rclone uses, which hides them from a glance and is no
  encryption. That is why the file exists only in memory and only for the transfer.
- A host whose key is not known is refused; nobody is asked to accept one during a transfer. Without the
  attachment `known_hosts`, the host has to be in your own `~/.ssh/known_hosts`: connect once by hand.

**Other destinations.** Anything else rclone can write to (WebDAV, FTP, other cloud storages) works with a remote
you define yourself with `rclone config`, named as `remote:path` in `.deploy.env` of the repository.

- For an SFTP remote of your own set its `known_hosts_file`; without it rclone accepts any host key.
- Your rclone configuration is read-only inside the container.

### Replacing root keys

A client that trusts root version N accepts version N+1 only if it is signed by the keys of both versions.

- `root` writes the new version with the signatures it is given and reports what is missing.
- Each further key holder runs `root-sign`.
- `status` fails until both thresholds are met.

### Several signers

One signature is enough for a release; further signers can add theirs. Every signer has keys of their own, so a
signature tells who it was, and a signer who leaves is removed without touching the keys of the others.

**A further signer joins.** In a checkout of the repository, with a keys directory or KeePassXC entry of their
own:

```bash
tufpub join -repo . -out /tmp/my-keys      # creates targets, snapshot and timestamp keys, all encrypted
```

It prints the key IDs and writes three `signer-*.pub` files. These are not secret, but a holder of a root key
has to make sure they really come from the new signer before adding them. Do not rely on the way the files were
sent:

1. Call the new signer.
2. Run `tufpub root` as below: it prints the IDs of the files you received and waits.
3. The new signer reads out the IDs that `tufpub join` printed.
4. If they match, type `yes`, then commit the new root version.

```bash
tufpub root -add-targets signer-targets.pub -add-snapshot signer-snapshot.pub -add-timestamp signer-timestamp.pub
```

`join` creates no root key: a further signer can publish and sign along, but cannot add or remove signers.
To give somebody a root key as well, see "Replacing root keys".

**Removing a signer.** `tufpub signers` lists the key IDs every role trusts, and which of them signed the
newest targets version. A holder of a root key removes the keys of the signer who leaves, by their public key
file or by the beginning of the key ID, and commits the new root version:

```bash
tufpub signers
tufpub root -remove-targets 2f3ac921 -remove-snapshot 9492b0b8 -remove-timestamp ebb34c4d
```

It shows the full key IDs and asks before it changes anything. From this root version on the removed keys are
no longer trusted, and their signatures no longer count. A role always keeps at least one key.

The three kinds of option side by side, here for targets; `snapshot` and `timestamp` have the same:

| Option | Effect |
|---|---|
| `-add-targets <file>` | the role keeps its keys and gets this one in addition |
| `-remove-targets <file or key ID>` | the role loses this key and keeps the others |
| `-targets <file>` | the role gets exactly the keys named, every other key is dropped |

**Publishing** is the same for everybody: `tufpub publish` signs with the signer's own keys.

**Signing along.** After a pull, a further signer adds a signature to what another one published:

```bash
tufpub cosign -repo .      # in the menu: "Add my signature"
```

What `cosign` does:

- It shows who signed the newest targets version and what it changed compared with the version before.
- It compares every file below `targets/` with the signed hash, and asks before it signs.
- What is signed stays the same; the file gets one more signature.
- Because the snapshot records the hash of that file, snapshot and timestamp are written again.

Commit, push and transfer as after a release. `tufpub status` and the menu then show that 2 of 2 signers signed.

Things to know:

- The signature is added to a version that may already be on the update host: `N.targets.json` changes its
  content under the same name. Clients handle that, the new snapshot names the new hash. Do not let a cache in
  front of the host keep metadata files for long.
- A site accepts a release as soon as one trusted signer signed it. Further signatures are a record of who else
  checked it. To make two signatures a condition, the threshold of the targets role would have to be raised;
  the tool does not offer that yet.
- The scheduled timestamp refresh keeps using the timestamp key stored as its secret. A signer's own timestamp
  key is for the timestamp written right after publishing or signing along.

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

## Installing

There are two ways to run `tufpub`, each for one place:

| Where | How | Why |
|---|---|---|
| On your own machine | in a container, with `scripts/docker.sh` | `tufpub` calls `keepassxc-cli` and `rclone`. The image brings both in versions that were tested together; what a system has installed differs from machine to machine and is the usual reason something fails |
| In a workflow | the program alone, called directly on the runner. The workflows that come with a metadata repository download it from a release and check its sha256, or compile it in the job | signing the timestamp and transferring need no KeePassXC, so the program and `rclone` are enough. How your runner gets them is up to you; ours install `rclone` with the package manager of the runner image |

### On your own machine: the container

`scripts/docker.sh` runs `tufpub` in a container. You need Docker and nothing else: no Go, no rclone, and no
KeePassXC command line, which a Flatpak or AppImage of KeePassXC does not put in `PATH` anyway.

```bash
git clone https://github.com/SimplySmart-IT/tufpub.git
cd tufpub
scripts/docker.sh --install     # puts a "tufpub" command into ~/.local/bin that calls this script
```

Then, in the directory of a metadata repository:

```bash
tufpub                          # the menu; the image is built at the first call
tufpub status
```

To update: `git pull` in the checkout, then `scripts/docker.sh --build` builds the image again. Keep the
checkout: the `tufpub` command calls the script in it. If `~/.local/bin` is not in your `PATH`, add
`export PATH="$HOME/.local/bin:$PATH"` to `~/.bashrc` or `~/.zshrc` and open a new terminal.

`tufpub version`, and the head line of the menu, show the commit the image was built from.

- Paths are the same inside the container as outside. Mounted are the current directory, the directory of the
  KeePassXC database, the keys directory, and what the menu remembers from earlier (repositories, their keys
  directories and databases). A directory the menu should switch to for the first time has to be named in
  `TUFPUB_DOCKER_MOUNTS` (several separated by `:`), or start `tufpub` in it once.
- `FORGEJO_TOKEN`, `TUFPUB_KEYS`, the `TUFPUB_KEEPASS_*` variables, `TUFPUB_THEME` and the `DEPLOY_*` settings
  of a transfer are handed on. Their values do not appear in a command line.
- For `tufpub deploy` the image brings `rclone`. From `~/.ssh` only `known_hosts` is mounted, read-only, to
  check the key of the host; your rclone configuration is mounted read-only as well. Your private SSH keys are
  not reachable from the container. A transfer that takes its login from the SSH agent instead of KeePassXC
  needs `TUFPUB_DOCKER_SSH_AGENT=1`: the container can then use every key the agent holds while it runs, so
  prefer a KeePassXC entry with a key of its own.
- `TUFPUB_DOCKER_ARGS` adds options to `docker run`, for example `--network <name>`.
- The container does not run as root: it runs with your user and group ID, so files it writes belong to you. It
  has no capabilities and cannot gain privileges (`--cap-drop ALL`, `no-new-privileges`), and it is removed when
  the command ends. Whether the Docker service itself runs rootless is a matter of your Docker installation.
- The image is about 730 MB, because the KeePassXC package brings its window libraries along.

### In a workflow: the program

What a workflow does with `tufpub`, signing the timestamp and transferring, needs the program and `rclone`,
and no KeePassXC. How they get onto the runner depends on your runners. The workflows that come with a metadata
repository assume a runner without Docker and offer two ways:

- **Download a released program** and check it: every release of this repository carries the programs for Linux
  and macOS and a file `SHA256SUMS`. The workflow downloads one file and uses it only if its sha256 is the one
  you wrote into the settings of your repository. Compare that hash once with a build of your own:
  `scripts/build.sh --all` on the same tag gives the same files.
- **Compile it in the job** from a commit you have reviewed: check out the source, set up Go, `go build`. That
  takes about a minute longer and needs no release.

Those workflows:

- download the program if `TUFPUB_URL` and `TUFPUB_SHA256` are set, else compile it;
- sign the timestamp with `tufpub timestamp` and transfer with `tufpub deploy`, which needs `rclone` 1.55 or
  newer on the runner;
- need `TUFPUB_ROOT_SHA256`: a workflow never decides by itself which root to trust.

On a runner that offers Docker, a job can run the container image instead. The workflows here do not do that,
so that they also work where Docker inside a job is not available or not wanted.

```sh
scripts/build.sh              # build bin/tufpub-<os>-<arch> for this machine
scripts/build.sh --all        # linux and darwin, amd64 and arm64
```

The script uses a local Go (1.27 or newer) if there is one, else the `golang` Docker image. `tufpub version`
prints the version the program was built from.

### Without Docker on your own machine

`scripts/build.sh --install` builds the binary and copies it to `~/.local/bin/tufpub` (`--install <dir>` for
another directory). This way is not tested: you then need `keepassxc-cli` and `rclone` (1.55 or newer) in your
`PATH`, in versions that work together, and a difference to the container is the first thing to rule out when
something fails.

## Tests

```bash
go test ./...            # unit tests
test/phptuf/run.sh       # end to end: releases, root rotation, pruning; verified with php-tuf (needs Docker)
```

## License

tufpub is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License
as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version
(`GPL-3.0-or-later`). It comes without any warranty. See [LICENSE](LICENSE).
