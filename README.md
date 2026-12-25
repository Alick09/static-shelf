<div align="center">

<img src="internal/server/web/favicon.svg" width="96" alt="">

# Static Shelf

**Every folder is a page. Drop it on the shelf and it's online.**

[![CI](https://github.com/Alick09/static-shelf/actions/workflows/ci.yml/badge.svg)](https://github.com/Alick09/static-shelf/actions/workflows/ci.yml)
[![Docker pulls](https://img.shields.io/docker/pulls/0009000/static-shelf?label=docker%20pulls&color=1f5c4d)](https://hub.docker.com/r/0009000/static-shelf)
[![Image size](https://img.shields.io/docker/image-size/0009000/static-shelf/latest?label=image&color=27406b)](https://hub.docker.com/r/0009000/static-shelf)
[![License: MIT](https://img.shields.io/badge/license-MIT-8c2f39)](LICENSE)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/dashboard-dark.png">
  <img src="docs/dashboard-light.png" width="860" alt="The dashboard: pages stand on a shelf like books, with a list of them below">
</picture>

</div>

You have a dozen small static things: a landing page, a game, a slide deck, an invitation, a prototype to show a client. Each one deserves a link, and none of them deserves its own subdomain, repository and deploy pipeline.

Static Shelf puts them all on one domain:

```
pages/
├── portfolio/        →  https://static.example.com/portfolio
│   ├── index.html
│   └── css/main.css
├── chess-clock/      →  https://static.example.com/chess-clock
└── wedding-2026/     →  https://static.example.com/wedding-2026  🔒
```

- **Absolute paths just work.** A page that asks for `/style.css` gets its own `style.css`, even though it lives in a subfolder. No `<base>` tag, no rebuild with another public path. [How?](#root-absolute-paths)
- **A dashboard you'll like opening.** Drop a folder or a ZIP on it to publish. Rename pages, replace everything at once, or update a single file, from a phone too.
- **A password for any page.** Two clicks, and visitors need it to get in.
- **Plain folders on your disk.** No database. Edit files, `rsync` or `git pull` them; changes are live at once.
- **Tiny.** One static binary in an image of about 10 MB, written in Go with no third-party dependencies.

## Quick start

```bash
mkdir -p pages/hello
echo '<h1>Hello from the shelf</h1>' > pages/hello/index.html

docker run -d --name static-shelf \
  -p 8080:8080 \
  -v "$PWD/pages:/pages" \
  --user "$(id -u):$(id -g)" \
  -e MASTER_PASSWORD=change-me \
  0009000/static-shelf:1
```

Your page is at <http://localhost:8080/hello>. The dashboard is at <http://localhost:8080> and opens with the master password.

## Behind Traefik

```yaml
services:
  static-shelf:
    image: 0009000/static-shelf:1
    restart: unless-stopped
    user: "1000:1000" # the owner of ./pages
    environment:
      MASTER_PASSWORD: ${MASTER_PASSWORD}
      TRUST_PROXY: "true"
    volumes:
      - ./pages:/pages
    networks:
      - traefik
    labels:
      - traefik.enable=true
      - traefik.docker.network=traefik
      - traefik.http.routers.static-shelf.rule=Host(`static.example.com`)
      - traefik.http.routers.static-shelf.entrypoints=websecure
      - traefik.http.routers.static-shelf.tls.certresolver=letsencrypt
      - traefik.http.services.static-shelf.loadbalancer.server.port=8080

networks:
  traefik:
    external: true
```

Adjust the network, entry point and certificate resolver to the names in your Traefik setup. The repository has a ready [`compose.yml`](compose.yml) that reads the domain and the password from `.env`.

> [!NOTE]
> Traefik 3 cuts off requests that take longer than 60 seconds to arrive. If large uploads fail on a slow connection, raise the limit in Traefik's static configuration: `--entrypoints.websecure.transport.respondingTimeouts.readTimeout=10m`.

Any other reverse proxy works too. It has to pass the original `Host` header and, with `TRUST_PROXY` on, set `X-Forwarded-For` and `X-Forwarded-Proto`.

## Dashboard

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/page-dark.png">
  <img src="docs/page-light.png" width="860" alt="A page opened in the dashboard, with its password settings and list of files">
</picture>

| To do this | Do that |
| --- | --- |
| Publish a page | Drop a folder or a ZIP anywhere on the dashboard, or press **Add page** |
| Update a few files | Open the page, then **Add or update files**. Same paths are overwritten, the rest stays |
| Deploy a new version | Open the page, then **Replace everything**. The swap happens only after the whole upload has arrived |
| Protect a page | Open the page, then **Set password** |
| Rename or delete | Open the page. A renamed page keeps its password |

Books get thicker as pages grow, and a lock on the spine means the page has a password.

You don't have to use the dashboard to publish. The `pages` folder is the source of truth, so this is a complete deploy script:

```bash
rsync -a --delete dist/ server:/srv/static-shelf/pages/portfolio/
```

## Root-absolute paths

Most static sites are built to live at the root of a domain, so their HTML says `/index.js` and not `index.js`. Put such a site into a subfolder of an ordinary web server and it falls apart.

Static Shelf looks at the page a request comes from:

| The page | asks for | and gets |
| --- | --- | --- |
| `/portfolio` | `/index.js` | `portfolio/index.js` |
| `/portfolio` | `/css/main.css` | `portfolio/css/main.css` |
| `/portfolio/css/main.css` | `/fonts/inter.woff2` | `portfolio/fonts/inter.woff2` |
| `/chess-clock` | `/index.js` | `chess-clock/index.js` |

It reads the `Referer` header and answers with a redirect to the real address, such as `/portfolio/index.js`. The redirect matters: every file keeps a single URL, so browsers never mix up cached files of two pages, and fonts, images and modules requested by a stylesheet or a script resolve as well.

When a page contains a folder with the same name as another page, the page's own folder wins.

A few things cannot work this way:

- **Pages that hide where requests come from**, for example with `<meta name="referrer" content="no-referrer">`. Use relative paths there.
- **Service workers** registered as `/sw.js`. Browsers don't allow redirects for them; register `sw.js` instead.
- **Client-side routing** that replaces the address with one outside the page. Set the router's base path to `/portfolio/`.

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `MASTER_PASSWORD` | | Password for the dashboard. Required |
| `MASTER_PASSWORD_FILE` | | Read the password from a file, such as a Docker secret |
| `TRUST_PROXY` | `false` | Set to `true` behind a reverse proxy. Without a proxy leave it off, or visitors can fake their address |
| `MAX_UPLOAD_MB` | `512` | Largest upload, before and after unpacking |
| `PAGES_DIR` | `/pages` | Folder with the pages |
| `DATA_DIR` | `$PAGES_DIR/.shelf` | Where page passwords (hashed) and the session key are kept |
| `LISTEN_ADDR` | `:8080` | Address to listen on |

## Versions

Releases follow [semantic versioning](https://semver.org). Pick the tag by how much you want to change on its own when you pull:

| Tag | You get |
| --- | --- |
| `1.0.0` | Exactly this release, forever |
| `1.0` | Fixes only |
| `1` | Fixes and new features, nothing that breaks your setup |
| `latest` | The current state of `main`, including unreleased changes |

## Good to know

**Permissions.** The container needs write access to the pages folder. Run it as the folder's owner with `--user` or `user:`.

**Backups.** Copy the `pages` folder. The hidden `.shelf` folder inside holds the page passwords, so keep it.

**Hidden files.** Files and folders that start with a dot, such as `.env` and `.git`, are never served. `.well-known` is the exception.

**Reserved address.** Everything under `/-/` belongs to the service. A health check is at `/-/health`.

## Security

- Page passwords are stored as salted PBKDF2-SHA256 hashes. After 10 wrong attempts an address has to wait 10 minutes.
- Changing a password signs out everyone who used the old one.
- Files are opened through Go's [`os.Root`](https://pkg.go.dev/os#Root), so neither a crafted path, a ZIP entry nor a symbolic link leads out of a page.
- **All pages share one origin.** A script on one page can act on others with the visitor's rights, and on the dashboard with yours if you are signed in. Only publish pages you trust. This is not a hosting service for strangers.

## Development

Go 1.27 or newer is all you need. The dashboard is plain HTML, CSS and JavaScript embedded into the binary, with no build step.

```bash
MASTER_PASSWORD=dev PAGES_DIR=./pages go run .
go test ./...
```

```
main.go             configuration and startup
internal/store      pages on disk: uploads, renames, passwords
internal/server     HTTP: serving pages, sessions, dashboard API
internal/server/web the dashboard itself
```

Every push to `main` is tested and published to Docker Hub as `latest` for `amd64` and `arm64`. A Git tag like `v1.2.3` publishes `1.2.3`, `1.2` and `1`.

## License

[MIT](LICENSE). The bundled Sofia Sans fonts are licensed under the [SIL Open Font License](internal/server/web/fonts/OFL.txt).
