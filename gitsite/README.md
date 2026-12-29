# gitsite

Publishes selected bare git repositories as a static site, in the spirit of
[stagit](https://codemadness.org/stagit.html) and
[alexwlchan's static git hosting](https://alexwlchan.net/2026/static-git/).
It serves `https://codegoalie.com/projects/`, including
`git clone https://codegoalie.com/projects/<name>.git`.

## How it works

- `projects.json` lists what is public. Anything not listed is never read.
- For each project, the default branch and the tags reachable from it are cloned
  into a temporary directory. Pages, tarball and the cloneable repository all come
  from that clone, so other branches and unreachable objects are not published.
- On mundungus a systemd user timer runs `gitsite publish` every 2 minutes. It
  does nothing unless the config, the binary or a published ref changed.
  Otherwise it rebuilds everything and deploys to a second Netlify site.
- The blog proxies `/projects/*` to that site, so pages use the blog's CSS.

Publishing makes the full history of the default branch public, including commit
emails.

## Adding a project

Add its name and description to `projects.json`, then `make deploy`. The name is
the repository's name in `/srv/git`, without `.git`.

## Preview and test

```sh
make serve   # clones the listed repos from mundungus, serves http://localhost:8000/projects/
make test
```

## First-time Netlify setup

1. Create a second, empty site in Netlify with no git repository connected. Note
   its Project ID (a UUID, not the site's name) and its `*.netlify.app` address.
2. Create a personal access token (User settings, Applications).
3. On mundungus, as `ubuntu`:

   ```sh
   mkdir -p ~/.config/gitsite
   install -m 600 /dev/null ~/.config/gitsite/env
   $EDITOR ~/.config/gitsite/env
   ```

   ```
   NETLIFY_AUTH_TOKEN=...
   NETLIFY_SITE_ID=...
   ```

4. From this directory, `make deploy`.
5. Proxy the blog to the new site, in the blog's `netlify.toml`:

   ```toml
   [[redirects]]
   from = "/projects/*"
   to = "https://resilient-scone-af3119.netlify.app/projects/:splat"
   status = 200
   force = true
   ```

6. Check that the headers for raw files survive the proxy:

   ```sh
   curl -sI https://codegoalie.com/projects/marel/raw/web/index.html
   ```

   Expect `content-security-policy: sandbox`, `x-content-type-options: nosniff`
   and `content-type: text/plain; charset=utf-8`. Without them, HTML files in a
   published repository run as pages on codegoalie.com.

## Logs

After a failed deploy, the same content is not retried for an hour, to stay
within Netlify's deploy limit; the log says so on each run. A change to the
config, binary or a published ref, or `-force`, retries at once.

```sh
ssh ubuntu@mundungus journalctl --user -u gitsite.service -n 50
ssh ubuntu@mundungus systemctl --user list-timers gitsite.timer
```

To publish again when nothing changed, on mundungus:

```sh
set -a; . ~/.config/gitsite/env; set +a
~/.local/bin/gitsite publish -config ~/.config/gitsite/projects.json -state ~/.local/state/gitsite -force
```

## Unpublishing

Remove the project from `projects.json` and `make deploy`. The next deploy
replaces the whole site without it. Then, in Netlify, delete the older deploys:
each stays reachable at its own address. Copies that people already cloned or
downloaded cannot be recalled.

To stop publishing altogether:
`ssh ubuntu@mundungus systemctl --user disable --now gitsite.timer`.

## Limits

- Netlify refuses `#` and `?` in file names and ignores case. Such files are
  renamed in the `files/` and `raw/` URLs (`_hash_`, `_q_`, `~2`). Clones and
  tarballs keep the real names.
- Diffs of files over 256 KiB, or changes over 128 KiB, are not shown. Files over
  200 KiB are not highlighted.
- Symlinks are shown as their target and never followed. Submodules are listed
  only.
