# tufpub (working name)

> **Status: proof of concept, not production-ready.** Commands, file layout and
> configuration can change without notice. Do not use it to sign releases that
> real sites depend on.

`tufpub` maintains a [TUF](https://theupdateframework.io/) repository for Joomla
extension updates. It writes metadata that the php-tuf version bundled in
Joomla (1.0.3, Joomla 5.1 and later) accepts.

**Tested on Linux only.** The tool, its scripts and this documentation have been tried on Linux. The build script
also produces macOS binaries, but nobody has run them yet, and Windows is not covered at all (the passphrase prompt
and the paths in the examples assume a Unix system). Contributions that make it work, or document how it works,
on other systems are very welcome.

## What works today

| Command | Purpose |
|---|---|
| `ui`, or no command | menu on the terminal: state of the repository and the commands below; see [The menu](#the-menu) |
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

`tufpub` without a command opens a menu for the repository in the current directory (`tufpub ui -repo <dir>` for
another one):

```
tufpub  ·  signed updates for Joomla extensions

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
                  Published files

Setup             Repository and keys
                  Settings of this repository
```

The upper half shows the state, the lower half what can be done; both are grouped, with the heading in front of
the first line of its group. "Release" lists the steps of a release in their order; after a step that signed
something, the menu moves on to the transfer and says so. "Add my signature" is the step of a further signer,
see "Several signers"; who works alone goes from 1 to 3. "Metadata" shows when each role expires: yellow in the
last fifth of its lifetime, red once expired; what needs attention is repeated as a line starting with `!`, with
what to do about it. In a directory without metadata the menu shows the first steps instead, numbered: where the
keys are kept ("Repository and keys"), `setup`, and the settings. In a terminal with fewer than 32 lines the
blank lines and the settings that are fine are left out.

The menu signs nothing itself. It asks for the values a command needs (repository and tag of a release, the
archive to withdraw, ...) and runs that command in a pane of its own, below the command line it runs. You stay
in the menu: the output appears there, and what you type goes to the command. Passphrase prompts, the summary of
a release and the confirmation by typing the version are therefore the same as on the command line, and a
password stays hidden while you type it. `Ctrl+C` stops the command, not the menu; `PgUp`/`PgDn` scroll through
longer output; `Enter` returns to the menu when the command has ended. Withdrawing asks once more in the menu,
because `withdraw` itself does not.

The pane is a pseudo-terminal, so it needs Linux or macOS. It shows plain text: a command that draws its own
screen would not work in it, and none of the `tufpub` commands does.

Where the keys come from is taken from `-keys`, `-keepass-db` and `-keepass-entry` or their environment
variables, as for every command.

Forms, lists and questions open as a dialog in the middle of the screen. In a form every field has its label
and, on the line below, its value: `–` while an optional field is empty, and "needed" next to the label of one
that has to be filled in. The field you are in is highlighted and its input line is coloured; what belongs into
it is explained at a fixed place below the fields. A value longer than the dialog shows its end and scrolls
sideways while you type; a form longer than the terminal scrolls with the field you are in. Text fields are edited as in a shell:
`←`/`→` move the cursor, `Home`/`End` (or `Ctrl+A`/`Ctrl+E`) jump to the start and the end, `Backspace` and
`Delete` remove one character, `Ctrl+W` the word before the cursor, `Ctrl+U` everything before it and `Ctrl+K`
everything after it. Pasted text is inserted at the cursor.

**Settings of the repository.** "Settings of this repository" (`e`) edits the update address (`base_url`) and
the Forgejo server (`server`) in `tufpub.json`. Everything else in that file stays as it is. The file belongs to
the repository: commit it. In a directory that holds no repository yet, the menu asks before it creates
the file, so that none is left behind where the menu was started by mistake.

**Several repositories, and their settings.** "Repository and keys" (`s`) lists the repositories opened before,
in three groups. "Open now" names the repository of the menu, with "Keys, KeePassXC and API token" as the first
entry of the list: `Enter` there opens the dialog with its settings. "Switch to" lists the others, the one used
last first: `Enter` opens one with the settings remembered for it, `x` takes one off the list (nothing is
deleted in that directory). "New" leads to the same dialog, empty, for a repository that is not in the list yet.
The settings are the keys directory, the KeePassXC database with the entries for the keys, for the API token and
for the transfer to the update host, and, for a token that is not kept in KeePassXC, a field to type it. A typed
token is kept in the memory of the menu until you leave it or open another repository, and handed to the
commands through their environment; it is never written to a file and never shown. The menu remembers the
settings per directory in `~/.config/tufpub/repositories.json` (paths and the name of the entry, never a key or
a passphrase). In a field that takes a path, `Tab` completes what you typed as a shell does (to the only match,
or as far as all matches agree, which are then listed). In "Publish a release", `Tab` in the empty repository
field goes through the Forgejo repositories releases were published from before. Also, `tufpub` started in a
known directory without key settings in the environment uses the remembered ones. Commands started from the menu
get the settings of the repository shown, not those of the environment the menu was started in.

Keys: `↑`/`↓` choose, `Enter` run, `Esc` back, `e` settings of the repository, `s` repository and keys, `r` reload, `T` switch between the two
color themes (it starts with `classic`, the blue-green one, and remembers what you choose; `TUFPUB_THEME=purple` or `classic` wins over that), `q` quit. The menu fills the
terminal.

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

`tufpub setup -repo repo -keys <dir>` starts a new repository in one step: it creates the four key pairs in
`<dir>`, which must be outside of the repository, and writes the root metadata. root, targets and snapshot get the
passphrase you type once; the timestamp key is written unencrypted for a scheduled job. `keygen` and `init` do the
same one by one, for example when the root key is created on another machine.


How long a new passphrase has to be is a setting of the repository, in `tufpub.json`:

```json
{ "min_passphrase": 12, "min_master_password": 8 }
```

These are the defaults. `min_passphrase` applies to passphrases of key files, `min_master_password` to the
master password of a KeePassXC database that `setup` creates. Lengths are counted in characters; neither can be
set below 8. Passphrases and databases that exist already are never checked.

`keygen` asks for a passphrase (at least 12 characters) and stores the private
key encrypted: Argon2id derives the key, XChaCha20-Poly1305 encrypts the seed.
Every command that signs asks for the passphrase again. It is read from the
terminal only, never from standard input, an argument or the environment, so
it does not end up in a shell history or a process list. The confirmation of
`release` is asked on the terminal too.

`keygen -plain` writes the bare seed instead. Use it for a key that a
scheduled job takes from a secret store, such as the timestamp key, and
delete the file once the secret is stored. `passwd` changes the passphrase of
an existing file, `passwd -plain` removes it.

The encryption protects a key file that is copied or lands in a backup. It
does not protect against someone who can watch the terminal while the
passphrase is typed. There is no way to recover a forgotten passphrase: for a
root key that means replacing the key with the other root keys, so keep a
backup of the key file and of the passphrase in different places.

Keep key files outside of every repository.

#### Where to keep the keys

A good place for the working copy is one directory per repository below your home directory:

```sh
export TUFPUB_KEYS=~/.local/share/tufpub/<repository name>    # in ~/.bashrc or ~/.zshrc
tufpub setup -repo . -keys "$TUFPUB_KEYS"
```

`setup` creates it readable by you alone (mode 700, key files 600). How safe is that? As safe as your user
account. Other users of the machine cannot read it. A program running under your account can, and so can anyone
with the disk if it is not encrypted. That is why the key files are encrypted with a passphrase: a copied file is
useless without it. So:

- use a long, random passphrase and do not store it next to the keys;
- turn on disk encryption on the machine;
- `timestamp.key` is written unencrypted for the scheduled job. Once its content is stored as that job's secret
  (and in the password manager, see below), encrypt the local copy: `tufpub passwd "$TUFPUB_KEYS/timestamp.key"`.
  It is still needed locally, because every release signs a new timestamp;
- keep `root.key` on a separate medium. It is needed once a year and when
  keys change.

#### Recommended: passphrase and keys in KeePassXC

`tufpub` can work with one entry of a [KeePassXC](https://keepassxc.org) database: the password of the entry is
the passphrase of the keys, the key files are its attachments. You then type only the master password of the
database, once per command. Tell `tufpub` which entry, in `~/.bashrc` or `~/.zshrc`:

```sh
export TUFPUB_KEEPASS_DB=~/Passwords.kdbx
export TUFPUB_KEEPASS_ENTRY=tufpub/<repository name>
# only if the database needs more than its password, e.g. a key file:
# export TUFPUB_KEEPASS_OPTIONS="--key-file /path/to/file"
# optional: the API token of the Forgejo server is the password of this entry of the same database
# export TUFPUB_KEEPASS_TOKEN_ENTRY=forgejo/read-token
```

`-keepass-db` and `-keepass-entry` do the same on a single call. `keepassxc-cli`, which comes with KeePassXC, must
be installed. Then:

```sh
tufpub setup -repo .       # creates the entry with a generated passphrase, the keys, and the root metadata
tufpub publish -repo . -source owner/extension -tag 2.1.0
```

If the database file does not exist yet, `setup` offers to create it: you confirm with `yes` and choose its
master password (typed twice; at least 8 characters, and below 12 a note reminds you of what it protects). The file and its directory are readable by you alone. A
database that should need more than a password, a key file for example, has to be created in KeePassXC itself.

There are two ways to use it, chosen by whether a keys directory is set:

| | Keys | You get |
|---|---|---|
| without `-keys` / `TUFPUB_KEYS` | only in the KeePassXC entry; read from there for every signature | no key file on disk at all (`setup` writes them to memory, `/dev/shm`, for the moment it needs them) |
| with `-keys` / `TUFPUB_KEYS` | encrypted in the keys directory, with a copy in the entry as backup | signing also works when the database is not at hand, with the passphrase typed |

In both, `setup` refuses an entry that exists already, and the master password is handed to `keepassxc-cli` on
standard input, never on the command line.

The timestamp key is stored unencrypted, because a scheduled job needs it. Take it from the entry to set that
job's secret:

```sh
keepassxc-cli attachment-export --stdout "$TUFPUB_KEEPASS_DB" "$TUFPUB_KEEPASS_ENTRY" timestamp.key
```

With a keys directory, encrypt the local copy afterwards: `tufpub passwd "$TUFPUB_KEYS/timestamp.key"` gives it
the passphrase of the entry, so it opens like the others.

To restore a keys directory on a new machine, export each attachment into it
(`keepassxc-cli attachment-export "$TUFPUB_KEEPASS_DB" "$TUFPUB_KEEPASS_ENTRY" root.key "$TUFPUB_KEYS/root.key"`,
and so on) and run `chmod 700 "$TUFPUB_KEYS"; chmod 600 "$TUFPUB_KEYS"/*.key`.

Whoever opens the database holds both the keys and the passphrase: protect it with a strong master password, and
a key file or hardware key if you can, and back it up. A key that should not live there, such as the root key of
a repository others rely on, can have its own passphrase and place: name it with `-key` or `-sign`, and it is
asked for on the terminal.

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

`publish` downloads the release. The API token for that comes from `$FORGEJO_TOKEN`. If that variable is not
set, it can come from KeePassXC: `-keepass-token <entry>` (or `$TUFPUB_KEEPASS_TOKEN_ENTRY`) gives the path of an
entry in the database, for example `forgejo/read-token`, and the password of that entry is the token. The token
is sent to that server only. The server comes from `-server` or from `"server": "https://git.example.org"` in
`tufpub.json`. `publish` then checks the release, shows what would be published, asks for the version as confirmation, and signs targets, snapshot and timestamp. `-dry-run` stops after
the summary.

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

`fetch` refuses drafts, and pre-releases unless `-prerelease` is given. It downloads one ZIP asset: the only one,
or, if a package is released together with its single extensions, the only one whose name starts with `pkg_`.
`-asset <name>` names it when neither applies or another one is wanted. It notes in `in/source.json` where the
archive came from, and it refuses to write into a directory that already holds another ZIP. `release -from in` takes the ZIP, `package.json`, `changelog.xml` and
`source.json` from that directory; `-zip`, `-package` and `-changelog` name the files one by one instead.

#### Checking who created the tag

If `tufpub.json` lists SSH public keys under `tag_signers`, `fetch` downloads nothing unless the tag of the release
is an annotated tag signed by one of them (`git tag -s` with `gpg.format = ssh`):

```json
{
  "tag_signers": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... releases"]
}
```

The entries are the lines of the `.pub` files, as in `authorized_keys`. `fetch` checks the signature itself and
does not rely on what the server says about it. It then reads `package.json` at the signed commit and notes the
commit and the fingerprint of the key in `source.json`. Without `tag_signers` it says that the signature was not
checked. OpenPGP signatures are not supported.

What this does and does not show: the tag with this name was created for this commit by someone who holds one of
the keys. A release that somebody else attached to a tag of their own is refused. It says nothing about the
archive, which is built and uploaded after the tag; and that `package.json` is the one of that commit is still the
server's word. The look at the summary of `release` stays necessary.

With `-from`, the origin of the archive is recorded in `<repo>/sources.json`. That file is not signed and not
published. It lets a deployment download archives that are not kept in the repository; whatever is downloaded must
match the signed length and hash. Target paths must not start with `metadata/`, which is reserved for the metadata
on the update host.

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

### Correcting the changelog

`release` only adds entries; it never changes one that is published. To correct a text, or to add the history of
versions released before this repository existed, edit a copy of the changelog and hand it in:

```sh
cp repo/targets/demo-updates/plg_content_demo/changelog.xml edited.xml    # then edit edited.xml
tufpub changelog -repo repo -path demo-updates/plg_content_demo -file edited.xml -key keys/targets.key
tufpub snapshot ... ; tufpub timestamp ...
```

It shows every entry that is added, changed or removed, and signs after you typed `yes`; `-dry-run` stops after
the summary. `<element>` and `<type>` are set from the published extension. It refuses a file that is no Joomla
changelog, that names a version twice, that drops the entry of a version still published (use `withdraw`), or that
adds a version newer than the newest published one.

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

`-dry-run` shows what would be transferred and deleted, `-metadata-only` transfers `metadata/` alone. Without a
KeePassXC entry the destination comes from the environment or from the file `.deploy.env` in the repository
(not in Git; settings only, nothing in it is executed): `DEPLOY_TARGET`, optionally `DEPLOY_TARGET_DOWNLOADS`,
written as `user@host:/path` for SFTP or as `remote:path` for a remote of your rclone configuration.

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
you define yourself with `rclone config`, named as `remote:path` in `.deploy.env` of the repository. For an SFTP
remote of your own set its `known_hosts_file`; without it rclone accepts any host key. Your rclone configuration
is read-only inside the container.

### Replacing root keys

A client that trusts root version N accepts version N+1 only if it is signed
by the keys of both versions. `root` writes the new version with the
signatures it is given and reports what is missing; each further key holder
runs `root-sign`. `status` fails until both thresholds are met.

### Several signers

One signature is enough for a release; further signers can add theirs. Every signer has keys of their own, so a
signature tells who it was, and a signer who leaves is removed without touching the keys of the others.

**A further signer joins.** In a checkout of the repository, with a keys directory or KeePassXC entry of their
own:

```bash
tufpub join -repo . -out /tmp/my-keys      # creates targets, snapshot and timestamp keys, all encrypted
```

It prints the key IDs and writes three `signer-*.pub` files. These are not secret. A holder of a root key
has to make sure the files really come from the new signer before adding them. Do not rely on the way the files
were sent: call the new signer and compare the key IDs. `tufpub root` prints the IDs of the files you received
and waits; the new signer reads out those that `tufpub join` printed. If they match, type `yes`, then commit the
new root version:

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

It shows who signed the newest targets version and what it changed compared with the version before, compares
every file below `targets/` with the signed hash, and asks before it signs. What is signed stays the same; the
file gets one more signature. Because the snapshot records the hash of that file, snapshot and timestamp are
written again. Commit, push and transfer as after a release. `tufpub status` and the menu show that 2 of 2
signers signed.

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
| In a workflow | the program directly on the runner, without Docker: downloaded from a release and checked against its sha256, or compiled in the job | a job starts from a clean image anyway, needs no KeePassXC, and installs `rclone` itself |

### On your own machine: the container

`scripts/docker.sh` runs `tufpub` in a container. You need Docker and nothing else: no Go, no rclone, and no
KeePassXC command line, which a Flatpak or AppImage of KeePassXC does not put in `PATH` anyway.

```bash
scripts/docker.sh --install     # puts a "tufpub" command into ~/.local/bin that calls this script
tufpub                          # the menu; the image is built at the first call
tufpub status
scripts/docker.sh --build       # build the image again after an update of the sources
```

`tufpub version`, and the head line of the menu, show the commit the image was built from. After `git pull`
nothing changes until you run `scripts/docker.sh --build`.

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

A workflow needs the program and nothing around it. There are two ways to get it onto the runner, and neither
starts a container:

- **Download a released program** and check it: every release of this repository carries the programs for Linux
  and macOS and a file `SHA256SUMS`. The workflow downloads one file and uses it only if its sha256 is the one
  you wrote into the settings of your repository. Compare that hash once with a build of your own:
  `scripts/build.sh --all` on the same tag gives the same files.
- **Compile it in the job** from a commit you have reviewed: check out the source, set up Go, `go build`. That
  takes about a minute longer and needs no release.

The workflows of a metadata repository do the first if `TUFPUB_URL` and `TUFPUB_SHA256` are set, else the
second. They sign the timestamp with `tufpub timestamp` and transfer with `tufpub deploy`, which needs `rclone`
1.55 or newer on the runner. Set `TUFPUB_ROOT_SHA256` there: a workflow never decides by itself which root to
trust.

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
