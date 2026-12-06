# The FAQ: Public Only, in a Container

Reference: DFC174
Created: 2026-12-06
Last modified: 2026-12-06

[Back to Index](./README.md)

Ross (2026-12-06), after building a FAQ for a friend's language, Jactl
(`~/src/jactl`, its DFC003), with what was learned here: "I decided to
only have the public facing faq to concentrate the hardening. I went the
LXD way and I think its good. I think we should do the same for ssql."

This builds [DFC171](./dfc171_faq_public_container.md) §4, which was
recommended on 2026-11-25 and not built until now, and retires the LAN
and tailnet instance of [DFC169](./dfc169_local_llm_faq.md) §11.

**In short:**

- **One way in.** The FAQ is public only, through Tailscale Funnel on
  :8443. The LAN and tailnet instance (`ssql-faq.service` on :8484) is
  retired, and so is its code: the address allowlist (`privateOnly`),
  `-lan`, `tailscale:PORT`, and `-public` (serving is now always the
  public mode). The safety work goes into one path.
- **In an LXD container with no network card** (`ssql-faq`). Two LXD
  proxy devices are its whole network: Funnel's connections in, and the
  Ollama filter out. It holds none of Ross's files, its processes are
  unprivileged uids on the host, and it is rebuilt from an image on every
  install.
- **The Ollama filter stays a system unit** (Ross's choice, 2026-12-06):
  a dynamic user, no capabilities, localhost only. Jactl's runs as Ross
  so that nothing needs sudo; ssql's was already built and is the
  stronger of the two. Changing its allow-list needs sudo, which is rare.
- **The host instance is retired**, the `ssql-faq` user, its unit and its
  nftables rule with it (`install.sh retire-host`). Its log is kept.

## 1. The layout

```
visitor ─▶ Funnel :8443 ─▶ tailscaled ─▶ host 127.0.0.1:8485
                                            │ LXD proxy "web"
                                            ▼
                     container ssql-faq (no NIC; nesting on; 4 GiB, 4 CPUs)
                       faq (uid 1000 inside, 1001000 on the host)
                         ssql-faq -serve -listen 127.0.0.1:8485
                           └─ each pipeline: systemd-run scope ▸ prlimit ▸ bwrap ▸ slim ssql
                         model and embedding calls ─▶ 127.0.0.1:11434
                                            │ LXD proxy "ollama" (bind=instance)
                                            ▼
                     host 127.0.0.1:11435  ssql-faq -ollama-filter (system unit, dynamic user)
                                            ▼
                     Ollama 127.0.0.1:11434 (GPU)
```

| Piece | Where | File |
|---|---|---|
| The service | the `faq` user's unit in the container | `scripts/faq/ssql-faq-public.service` |
| The filter | a system unit on the host | `scripts/faq/ssql-faq-ollama-filter.service` |
| Image, container, probe, check, Funnel | as Ross, no sudo | `scripts/faq/install.sh` |
| Filter install, retiring the host instance | `sudo` | `scripts/faq/install.sh filter`, `retire-host` |
| The log | host `~/.local/state/ssql-faq-public/`, mounted `shift=true` at `/var/lib/ssql-faq` | `scripts/faq/review.sh` |

`TestFilterUnitPassesThePublicModels` ties the pieces together: the
filter passes the public unit's model and context; install.sh's proxy
"ollama" leads from where the unit's `OLLAMA_HOST` points to the
filter's port; its proxy "web" reaches the unit's `-listen`.

## 2. The walls, from the visitor inwards

1. **The public mode** (`public.go`, DFC169 §12): loopback listen and
   loopback peers only, visitors keyed by Funnel's `X-Forwarded-For`,
   10 questions an hour per visitor and 200 a day, `sameSite`, the CSP,
   and a log with no addresses. Unchanged, except that it is now the only
   mode.
2. **The validator and the jail** (DFC169 §11, §12.16): only ssql stages
   joined by `|`; a transient scope, prlimit, and bubblewrap with every
   namespace unshared. Unchanged.
3. **The container** (DFC171 §2):
   - **Network:** no NIC. The LAN, the tailnet, the internet and every
     host port are unreachable, except the two proxies.
   - **Files:** none of Ross's. The app tree is root-owned and read-only
     to `faq`. The one writable host path is the log directory.
   - **Contents:** no ssh server, no snapd; nothing listens but the FAQ
     and the proxy (probed).
   - **Identity:** root inside is an unprivileged uid on the host.
   - **Rebuilt on every install:** nothing survives but the log.
4. **The filter** (`ollamafilter.go`, DFC169 §12.17): only `POST
   /api/chat` for gemma4:26b and `POST /api/embeddings` for
   nomic-embed-text, only the keys the FAQ sends.

What the container replaces: the host instance's hardening list (a dozen
unit directives, each found by probing) and the nftables rule keyed on
the `ssql-faq` uid. The unit inside keeps the cheap directives as defence
in depth.

## 3. Decisions

- **Public only.** As for Jactl: two instances meant two sets of walls,
  and the LAN one ran as Ross. Ross uses the public FAQ like a visitor.
- **The filter stays a system unit** (above).
- **Funnel is unchanged.** It already points at 127.0.0.1:8485, where the
  container's proxy now listens, so no `tailscale funnel` step.
- **The faq user is uid 1000 in the container**, so the log on the
  shifted mount is Ross's on the host (Jactl's DFC003 §3: with the
  image's default 1001 the log belonged to another host user).
- **The logs are kept.** `retire-host` copies the host instance's log to
  `~/.local/state/ssql-faq-public/host-instance/`; the LAN instance's
  stays in `~/.local/state/ssql-faq/`. `review.sh -old` reads both.
- **A trial beside the running FAQ.** `SSQL_FAQ_PORT` puts the
  container's host side on another port, so it can be probed before the
  switch-over; `SSQL_FAQ_DIRTY=1` lets that trial run uncommitted code.

## 4. Building it (2026-12-06)

- **The image** (`install.sh base`): Ubuntu 24.04, upgraded, with
  bubblewrap; no openssh-server or snapd; the `ubuntu` user removed and
  a `faq` user (uid 1000, lingering) added. 314 MiB, built in a few
  minutes in a throwaway container `ssql-faq-builder`, the only one that
  ever has a network card.
- **A trial beside the live FAQ.** The container was installed with its
  host side on 127.0.0.1:8488 (`SSQL_FAQ_PORT=8488`) while the host
  instance kept 8485 and Funnel. All 20 probe checks passed, and so did
  `install.sh check http://127.0.0.1:8488` (the page, health, the three
  refusals, a question as a script, a `?q=&columns=` link in headless
  Chrome). A two-file question with pasted rows ran verified on them
  (`ran_on: your-rows`), so a visitor's files work under the unit's
  `ProtectSystem=strict` and `PrivateTmp`.
- **The probe watched failing.** A network card put back (`lxc config
  device remove ssql-faq eth0`) failed four checks: the card, and the
  routes to the LAN, the tailnet and the internet. Nesting off failed
  "nesting on" and "a jailed pipeline runs". Each was then reinstalled
  clean, and all 20 passed again.
- **One fault in the probe itself.** "Nothing listens but the FAQ and
  the proxy" failed on the first run: `ss` prints systemd-resolved's stub
  as `127.0.0.53%lo:53`, which the filter expected without the `%lo`.
  Nothing unexpected was listening.
- **The wiring test.** `TestFilterUnitPassesThePublicModels` now reads
  `install.sh` as well as both units. It failed on a `-listen` port the
  proxy does not reach, and on a `FILTER_PORT` that is not the filter's.
- **The code.** `TestPublicInstance` failed with `publicOnly` taken out of
  the handler (a LAN address got 200): it is the test that serving is
  public only. The tests now send every request as Funnel delivers it,
  from loopback with a forwarded address, and check the log for that
  address.

## 5. Switching over

- **The first `sudo install.sh retire-host` did nothing.** install.sh
  defined its container step as a shell function `install`, which hides
  coreutils' `install` from the whole script; retire-host's `install -d`
  ran the container install, as root, and it stopped at its first check
  (no stage in root's home). Nothing had been changed yet: the host
  instance kept serving. The function is `install_ct`, and
  `TestInstallScriptShadowsNoCommand` fails on a function named like a
  command on PATH.
- **The second run** copied the host instance's log (183 KB) to
  `host-instance/`, stopped the instance, removed its nftables rule and
  unit, and removed the `ssql-faq` user, group and `/var/lib/ssql-faq`
  (`userdel` kept the group because Ross was a member; `groupdel`
  removed it). The container was installed on 127.0.0.1:8485 from the
  stage of 2c4e7eac a minute later; Funnel, unchanged, reached it at once.
- **Live checks:** all 20 probe checks, and `install.sh check` through
  `https://derra.tail3f2e6c.ts.net:8443` (the page with HEAD's script,
  health, the three refusals, a question as a script, a
  `?q=&columns=` link in headless Chrome). `review.sh -old` reads the 307
  questions of the two retired instances.

## 6. Left open

- **Kernel bugs.** As DFC171 §5: the jail and the container share
  derra's kernel. Keep it updated; probe gVisor before a VM if it starts
  to matter.
- **A seccomp filter in the jail.** Cheaper now there is one path.
- **A monthly rebuild** of the base image (`install.sh base && install.sh
  install && install.sh probe`) for the userland and bubblewrap.
- **DFC173** (a hosted model, WASI as the jail) is parked; neither
  conflicts with the container.
