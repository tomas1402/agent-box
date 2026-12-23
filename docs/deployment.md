# Installing agent-box on a Linux node

A node is a Linux machine where the agents' box runs: a container with memory, CPU and process limits, where
the `agent` user's SSH sessions land. `install.sh` installs it idempotently and with a backup. This document
is for the first node and for updating it.

File paths and `box.env` variables keep their original Spanish names.

Convention: `<node>` is the node's name (`[a-z0-9-]+`, for example `nodo-a`). `config/box.env.<node>.example`
must exist in the repo; the included examples are `nodo-a` and `nodo-b`. For a new node, copy one of them
under the chosen name and adjust the limits.

## Requirements

- Ubuntu 24.04 (another version only gives a warning), with root access (`sudo`).
- Packages: `docker`, `python3`, `jq`, `curl`, `ipset`, `iptables`, `getent`, `sha256sum`, `systemd-run` and
  `rsync`. Report mode says which are missing.
- An `agent` user on the host (its uid must match `AGENT_UID` when building the image).
- If `RUNTIME=runsc` in `box.env`: gVisor registered in docker (`runsc install` and restart docker). The
  installer warns if it is not.
- The box image (`IMAGE` in `box.env`) built on the node. `install.sh` does not build it:
  `docker build --build-arg AGENT_UID=$(id -u agent) -t <IMAGE> image/` (see `image/Dockerfile`, an example of
  a complete box to adapt).
- To operate it remotely: an ssh alias for the node's admin user (not `agent`'s), for example `nodo-a-admin`,
  and `config/nodos.json.example` copied to `~/.config/agent-box/nodos.json` on the operator's machine.

## Steps

1. **Copy the repo to the node** (no git on the node), from the operator's machine:

   ```
   rsync -a --delete ./ nodo-a-admin:/tmp/agent-box/
   ```

2. **Report mode** (writes nothing). On the node:

   ```
   sudo /tmp/agent-box/install.sh --node <node>
   ```

   It prints, for each step, what exists, what differs and what it "would do", plus warnings (missing
   packages, runtime, network with another subnet). Review all of it before continuing.

3. **Review the limits.** If `/etc/agent-box/box.env` already exists, the installer does not overwrite it (it
   belongs to the operator): it shows the diff against the example. If it does not exist, it creates it from
   `config/box.env.<node>.example`. Adjust `MEM_GB`, `CPUS`, `WORKERS_MAX`, `GIT_NAME` and `GIT_EMAIL` to the
   machine before creating the box. `box.env` is the only source of limits.

4. **Apply.**

   ```
   sudo /tmp/agent-box/install.sh --node <node> --apply
   ```

   Each step is skipped if it is already the same. With `--recreate-box` it also recreates the box, and only if
   there are no live agents (if there are, `boxctl box-restart` rejects with exit 6 and touches nothing).

   `install.sh` does not install `boxd`. Build it for the node (here, x86-64) and copy it, leaving the previous
   one next to it:

   ```
   (cd boxd && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build \
     -ldflags "-X main.version=$(git describe --tags --always)" -o /tmp/boxd-linux ./cmd/boxd)
   scp /tmp/boxd-linux nodo-a-admin:/tmp/boxd
   ssh nodo-a-admin 'sudo cp -a /usr/local/bin/boxd /usr/local/bin/boxd.bak; sudo install -m 755 /tmp/boxd /usr/local/bin/boxd; boxd version'
   ```

   `boxd` and `boxctl` are updated together: `boxctl` deletes dependencies from idle worktrees and `boxd` is the
   one that says `prepare` must be run (`sin_dependencias`, missing dependencies). Their options on the node go
   in `/etc/agent-box/boxd.conf`.

   With automatic updates on (next section) this step is only needed the first time.

5. **Secrets.** The value goes in through stdin, never as an argument. The box picks them up at the next
   `boxctl box-restart`. First, create the directory:
   `sudo install -d -m 750 -o root -g agent /etc/orca-agent`. Then:

   ```
   gh auth token | ssh nodo-a-admin sudo orca-secret-set GH_TOKEN
   ```

6. **Suite queue hook inside the box** (optional): enables `gate-lock.sh` and the `cola-suites.sh` hook for
   the box's `agent` user. From the operator's machine:

   ```
   ssh nodo-a 'bash -s' < caja/instalar-en-caja.sh
   ```

   It only affects Claude Code sessions started afterwards.

7. **Egress firewall** (a step of its own; `install.sh` does not do it). Better with no agents, because it cuts
   whatever is not in `config/egress-allowlist.txt`:

   ```
   sudo boxctl firewall apply --deadman 600     # auto-rollback after 10 minutes
   sudo boxctl firewall verify
   sudo boxctl firewall confirm                  # only if verify was all ok
   sudo touch /etc/agent-box/egress-habilitado
   sudo systemctl enable agent-box-egress.service  # reapplies at boot
   ```

   It is applied in the `DOCKER-USER` chain, only to traffic coming in from the box's bridge (`NETWORK_BRIDGE`): it
   does not touch the host's `INPUT` or `OUTPUT`, so it locks nobody out of the node. It cuts the LAN,
   `100.64.0.0/10` and link-local before applying the allowlist.

## Automatic updates

**Upgrading from v0.2.0 or older** needs `install.sh` once (the steps above), because command and option names
in `boxd.conf` changed and the old updater cannot test this version. Several `box.env` variables were renamed
too (for example `NODE`, `NETWORK`, `GC_APPLY`), and the installer does not overwrite an existing `box.env`:
compare it with `config/box.env.<node>.example` and rename them by hand. It stops before
changing anything if it finds old names in `box.env` or `boxd.conf`. Recreate the shared box afterwards
(`--recreate-box`): its own limits file is written when it is created.

`agent-box-actualizar.timer` looks every 15 minutes for the latest version published in the repo named in
`/etc/agent-box/actualizar.conf` and leaves `boxd`, `boxctl`, its modules and the updater itself at that
version. It ships off; turn it on with `install.sh --node <node> --apply --auto-update`, or with
`sudo systemctl enable --now agent-box-actualizar.timer`.

**It cuts nothing.** `boxd` is not a service: each gate is a process that already has its binary open, and the
replacement is a rename. It does not stop or recreate boxes.

Before installing it verifies the signature, compares the package's sha256 and runs the new version against a
copy of the node's state: it must see the same boxes as the installed one. Afterwards it tests it again in
place. If anything fails, it restores the previous one, records it in `/var/log/agent-box.jsonl` and does not
retry that version.

```
sudo agent-box-actualizar             # what is installed and what is published; changes nothing
sudo agent-box-actualizar --rollback    # restores the previous one and discards the current one on this node
sudo systemctl disable --now agent-box-actualizar.timer
```

**What it does not touch**: `box.env`, `boxd.conf`, the harnesses, the tools, `orca-agent-shell`, the
allowlist, the firewall, the image, the systemd units and old-model boxes (`boxd migrate`). If a version needs
any of that, its notes say so and it goes through `install.sh`.

**Who it trusts**: the keys in `/etc/agent-box/firmantes` (signers), not the GitHub account. What is signed is
`manifest.json`, which carries the version and the sha256 of each package. A version without a signature, or
signed with another key, is not installed, and without that file none is installed. Whoever takes over the
account can stop new versions, or leave a node stuck on an old one you signed; to slip something of their own in
they need you to approve it when signing. If you maintain your own fork, use your key.

The key is created once, **with a passphrase** and on the publisher's machine (never on GitHub or on a node):

```
ssh-keygen -t ed25519 -C agent-box-release -f ~/.ssh/agent-box-release
```

and its public part is put on each node:

```
echo "agent-box-release namespaces=\"agent-box-release\" $(cat ~/.ssh/agent-box-release.pub)" |
  ssh nodo-a 'sudo tee /etc/agent-box/firmantes'
```

To change it, add the new one on another line, publish with it and delete the old one. The updater of `v0.2.0`
and earlier does not check the signature: it requires it from the next version on.

**Before publishing the first signed version, put `firmantes` on all nodes.** They install it anyway, but one
that does not have it stays on that version, with an error every 15 minutes in `/var/log/agent-box.jsonl`,
until you add it. Then confirm the new updater is in place:
`grep -c verificar_firma /usr/local/bin/agent-box-actualizar`. It gives 0 if the installation failed and
`v0.2.0` restored its own.

**Publishing a version**:

1. A `vX.Y.Z` tag on `main`. The `release` workflow runs the tests; it publishes nothing.
2. `ops/publicar.sh vX.Y.Z`, on the machine that has the key. It shows the commits and files coming in since the
   last signed version, asks for confirmation, builds from the tag, signs and publishes. The first time there is
   no signed one: it takes the commit to review from, `ops/publicar.sh vX.Y.Z <commit>`.

A merge to `main`, or a tag without step 2, does not reach the nodes. Before confirming, look at the commits in
the list: the signature says you approved them.

## What gets installed and where

| What | Where |
|---|---|
| Node limits (not overwritten if present) | `/etc/agent-box/box.env` |
| CLI and agent shell | `/usr/local/bin/boxctl` and its modules (`disco.py`, `shipeo.py`), `orca-agent-shell`, `orca-secret-set` |
| Updater and where it takes versions from | `/usr/local/bin/agent-box-actualizar`, `/etc/agent-box/actualizar.conf`; previous versions in `/var/lib/agent-box/actualizar` |
| Keys that may sign a version (added by hand) | `/etc/agent-box/firmantes` |
| Egress firewall and its allowlist | `/usr/local/sbin/agent-box-egress`, `/etc/agent-box/egress-allowlist.txt` |
| Systemd units | `/etc/systemd/system/agent-box-*.service` and `.timer` |
| Operations audit log (JSON, one per line) | `/var/log/agent-box.jsonl` |
| Box docker network (fixed subnet and bridge) | `NETWORK`, `NETWORK_SUBNET`, `NETWORK_BRIDGE` from `box.env` |
| The box's persistent `~/.orca` | `ORCA_STATE` (owner `agent`, mode 700) |
| Persistent `~/.claude` (if `CLAUDE_STATE` is set) | `CLAUDE_STATE` |
| Files for inside the box | `$WORKSPACE/.agent-box/caja` |
| Backups of what was replaced | `/root/backups-agent-box/<date-time>/` |

Enabled timers: `agent-box-mantenimiento` (04:00, image and cache cleanup), `agent-box-egress-refresh`
(re-resolves the allowlist), `agent-box-gc` (processes, every 10 min), `agent-box-gc-disco` (04:30),
`agent-box-vigia` (memory watchdog, every 30 s) and `agent-box-enfriar` (every 5 min: `boxd cool --apply` stops
the WI boxes without real activity for `cool-min` minutes; the worktree stays and any boxd verb starts it
again).

`install.sh` does **not** apply the firewall, does not touch secrets, does not build the image, does not touch
the host network or iptables `INPUT`/`OUTPUT`, and does not touch other applications on the host.

## GC and watchdog

The GC timers start in **dry run**: with `GC_APPLY=` empty in `box.env` they only read `ps` and write to the
audit log. `boxctl gc` covers orphan processes without a `claude` parent, suites that exceed `SUITE_MAX_MIN` or
`SUITE_MAX_GB`, `/tmp`, dependencies and build output of idle worktrees (see "Slimming" in `contract.md`) and
`seguro` (safe) worktrees. The watchdog (`gc --scope memory`) alerts at `MEM_ALERT_PCT` and cuts the largest
suite at `MEM_CUT_PCT`, because under gVisor the cgroup OOM kills the whole box.

To enable it: read the audit log (`sudo boxctl logs -n 200`, `gc-plan` entries) and, if what it would kill is
correct, set `GC_APPLY=--apply` in `/etc/agent-box/box.env`. To go back to dry run, leave it empty.

`boxctl salvage --apply` saves a snapshot of each dirty worktree in `refs/wip/<branch>/<ts>` and pushes it
without force; `box-restart` always runs it first and stops if it fails.

## Verifying

```
sudo boxctl --json status            # deriva == [] (no drift) and node capacity
sudo /tmp/agent-box/install.sh --node <node>     # report mode: everything "same", 0 changes
systemctl list-timers 'agent-box-*'
sudo boxctl firewall status
```

From the operator's machine, with `nodos.json` configured: `boxctl --json --node <node> status` and
`boxctl --json nodes`. A suite launched with `gate-lock.sh test auto -- <command>` inside the box must wait its
turn according to free RAM. With the firewall active, inside the box `api.github.com` must resolve and be
reachable, and a host outside the allowlist must not be.

## Rolling back

- **Binaries, scripts and units**: restore from `/root/backups-agent-box/<date-time>/`
  (`sudo cp -a /root/backups-agent-box/<date-time>/usr/local/bin/* /usr/local/bin/`, the same for
  `/etc/systemd/system`) and `sudo systemctl daemon-reload`.
- **Timers**: `sudo systemctl disable --now agent-box-mantenimiento.timer
  agent-box-egress-refresh.timer agent-box-gc.timer agent-box-gc-disco.timer
  agent-box-vigia.timer agent-box-enfriar.timer`.
- **Firewall**: `sudo boxctl firewall remove` (or wait for the auto-rollback if it was not confirmed) and
  `sudo rm /etc/agent-box/egress-habilitado`.
- **Box network**: `sudo docker network rm <NETWORK>` (with the box stopped).
- **Config**: `box.env` is never overwritten; if it was edited, restore it by hand.
- **Box**: `sudo boxctl box-restart` recreates it from `box.env`; the workspace, `ORCA_STATE` and
  `CLAUDE_STATE` survive. If only DNS fails under gVisor, try `NETWORK=bridge` in `box.env` and recreate.
