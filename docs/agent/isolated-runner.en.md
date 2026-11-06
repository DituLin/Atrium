# Isolated development runner

[中文](isolated-runner.md)

Current stage: the dedicated VM, pinned Go image and eight real synthetic boundary cases were validated. A subsequent daemon integration completed live Codex candidate generation, VM baseline failure/candidate success, report-bound simulated human delivery and real daemon-kill recovery. See [isolated test reports](development-testing.en.md). The original proposal manifest stays statically validated/unverified; no general L5 capability or automatic repository application is claimed.

## Pinned installation

Requires Apple Silicon, macOS 13.5+, existing Python 3.12+ and system OpenSSH. The current host has macOS 15.2 and virtualization support. No Homebrew formula, global Docker context switch, or additional project-directory permission is needed. Run from trusted, fixed-revision source:

```sh
python3 deploy/agent/runner.py install --root /absolute/private/agent-runner
python3 deploy/agent/runner.py start --root /absolute/private/agent-runner
python3 deploy/agent/runner.py pull --root /absolute/private/agent-runner
python3 deploy/agent/runner.py inspect --root /absolute/private/agent-runner
python3 scripts/agent/runner-canary.py --root /absolute/private/agent-runner
python3 deploy/agent/runner.py stop --root /absolute/private/agent-runner
```

The parent directory must exist. The script creates a `0700` root; an existing directory must have its ownership marker or installation refuses to overwrite it. Parent paths are opened with no-follow directory descriptors; existing output leaves must be regular files. Metadata and archives use private atomic writes; synthetic host secrets use unique exclusive creation. Loader and canary entry points verify root ownership/mode, the regular ownership marker, matching repository dependency lock, and installed file hashes before network or VM work. These controls prevent accidental or planted link targets; they do not claim a sandbox against an attacker controlling the same host account. `install` does not start a VM; `start` does not run tasks; `pull` downloads the pinned Go image separately. The commands above install no login service and delete no other Docker instance. Do not expose these operator commands as arbitrary model shell tools.

[runner-lock.json](../../deploy/agent/runner-lock.json) pins Colima 0.10.3, Lima 2.2.1, Docker CLI 29.9.3, the Ubuntu 24.04 Colima-core 0.10.4 image SHA512, and the Linux arm64 manifest digest of Go 1.26.10-bookworm. Colima/Lima digests come from official release assets. The Docker CLI SHA256 was recorded after its first official HTTPS download; no independent signature or upstream checksum list is claimed. The Go image identity was returned by the official registry and independently computed from manifest bytes. Installation rechecks downloads and records hashes of `bin`, `share`, and configuration; subsequent commands verify them before execution. Successful Colima startup rewrites its own configuration, after which its trusted new hash is recorded. This is not a signed defense against an attacker controlling the same user account.

Only Lima's exact documentation convenience link `share/doc/lima/templates → ../../lima/templates` is skipped; real templates remain in `share/lima/templates`. Other links, special files, and escaping archive entries are rejected. Upstream bundled license materials are retained. Colima uses MIT, Lima/Docker CLI Apache-2.0, Go BSD-3-Clause; Ubuntu/Debian image packages have individual licenses. Do not describe the entire image as MIT-licensed.


The current fixed VM image had a dangling `/etc/resolv.conf` link to an absent `systemd-resolved` service. Bootstrap now requests control-plane DNS `1.1.1.1` and repairs that file only when it is missing. Actual VM registry TLS still timed out on this host; the successful fallback was:

```sh
python3 deploy/agent/runner-fetch-image.py --root /absolute/private/agent-runner
```

This fixed-purpose downloader anonymously fetches only the locked official Go manifest/config/layers on the host, verifies every SHA256 and size, and creates an OCI archive without extracting layers. It imports through the dedicated Docker socket and requires the loaded `RepoDigests` to match the original locked digest. It neither restores the host proxy in the VM nor gives task containers networking. The observed download was 287,339,888 bytes; it is cached under the private runner root. OCI metadata and blobs are capped at 32 layers, 512 MiB per blob and 2 GiB total. A registry redirect must remain HTTPS and does not receive the anonymous authorization header.

## Recovery and monitoring after login

After installation, initial startup and image import, optionally install the user login service:

```sh
python3 deploy/agent/install-runner-launchd.py \
  --python /absolute/python3.12 \
  --service /absolute/fixed-release/deploy/agent/runner-service.py \
  --root /absolute/private/agent-runner
```

Use the resolved absolute Python executable and a service file from a fixed release. The installer exclusively creates `~/Library/LaunchAgents/com.atrium.agent-runner.plist` with mode `0600`, refusing existing files. For upgrades, unload and back up the old configuration before explicitly replacing it. The service runs after the current user logs in and checks every 60 seconds. It does not guarantee operation before login or FileVault unlock. Unload this login service before planned downtime, or its next check will start an explicitly stopped VM again.

Each check verifies installed file hashes and acquires the task controller's shared lock. An already running VM receives resource, isolation, Docker and pinned-image checks only. The fixed startup command runs only when both Colima and Lima explicitly report the existing VM as `Stopped` and its disks/configuration are valid. Missing, broken, inconsistent or unknown state never triggers recreation, reset, download or image pull. Startup disables configuration saving and never re-attests the installation inventory; original hashes and isolation are checked again afterward.

Startup intent is durable before spawning the CLI. A supervisor in an independent session holds the task lock; the startup CLI does not inherit it, preventing long-lived Lima processes from retaining the queue lock. The supervisor completes its bounded startup/checks if the foreground process dies. If the supervisor also stops, later checks retain unresolved intent and report `startup_unknown` even when the VM appears running. New test jobs are rejected, while exact cleanup of existing jobs remains available. An operator must confirm that the old startup process has ended before repairing state; observing a running VM alone cannot clear intent. Limits are three starts per hour, 60–900 second failure backoff, 240 seconds per start and 64 KiB combined CLI output. Atomic status files use mode `0600`, a 16 KiB limit, and only fixed codes, times and hashes. LaunchAgent does not accumulate raw CLI logs.

The dashboard reads `service/status.json`; data older than 180 seconds is stale, while missing, invalid and unconfigured states are distinct. Page requests never start or probe the VM, and the recorded program hash does not continuously attest unchanged code. Ready means only that the latest environment check passed, not that business tasks, models or the whole system are healthy.

## Boundaries

The dedicated VZ VM uses 2 vCPUs, 4 GiB memory, a 4 GiB root disk and an 8 GiB data disk (12 GiB total virtual capacity; download caches, logs, and actual sparse storage are separate). Host mounts, SSH agent forwarding, personal SSH config changes, dynamic TCP/UDP forwarding, Rosetta/binfmt, and Kubernetes are disabled. Dedicated `HOME`, `COLIMA_HOME`, `LIMA_HOME`, `DOCKER_CONFIG`, cache, and temporary directories live under the runner root. Only explicit environment variables are passed; API keys, SSH agents, and Docker contexts are not inherited. Lima separately discovers macOS system proxies even with a clean environment; all eight lowercase/uppercase proxy variables are explicitly empty in VM configuration and startup flags to suppress that automatic propagation. The trusted controller uses an explicit private Unix socket that is never mounted into task containers.

Installation downloads and VM image pulls need internet access; Colima system initialization may also access distribution package repositories. This does not give task containers network access. Every synthetic job uses `--network none`, a non-root UID, read-only root, no capabilities, `no-new-privileges`, no host mounts, and no published ports. Limits are 1 CPU, 512 MiB memory with no additional swap, 128 PIDs, a 32 MiB `/work` and 384 MiB `/tmp` tmpfs (explicit `exec` on `/tmp` is necessary for the compiled test binary; `nosuid,nodev` remain enabled). Docker logging is disabled; the host captures bounded output. Synthetic source enters via stdin tar. Go uses `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`, and `-mod=readonly`. Missing dependencies must fail explicitly, without silent downloads.

`runner-canary.py` accepts only the dedicated runner path, never commands, source, or model input. All source is fixed synthetic repository content; the host neither compiles nor executes it. Checks cover UID/capabilities, unavailable host secrets/auth/sockets, loopback-only interfaces, failed TCP/DNS/IPv6 connections, actual cgroup settings, read-only root and tmpfs capacity, missing offline dependencies, a failing sample→handwritten repair→passing tests, and force deletion after descendant timeout or output limits. Evidence is private `evidence/canary.json`. Handwritten repair is not a completed model-generated patch loop. The recorded run also observed actual OOM killing, PID exhaustion and increased CPU throttling counters. These results apply to this pinned synthetic profile, not arbitrary repositories or continuous health.

The bounded daemon integration now requires explicit repository commits and file scopes, a fixed test profile, job ownership/recovery scans and bounded output. Applying changes to the original repository remains unsupported and requires a separate future authorization mechanism. A new directory is not a sandbox; isolation claims require actual VM/container verification. Containers share the dedicated VM kernel; no resistance to unknown kernel or virtualization escapes is claimed.

## Official sources

- [Colima v0.10.3 release and digests](https://github.com/abiosoft/colima/releases/tag/v0.10.3), [pinned defaults](https://github.com/abiosoft/colima/blob/v0.10.3/embedded/defaults/colima.yaml), [pinned VM image digest](https://github.com/abiosoft/colima/blob/v0.10.3/embedded/images/images.txt)
- [Lima v2.2.1](https://github.com/lima-vm/lima/releases/tag/v2.2.1), [Lima mount semantics](https://lima-vm.io/docs/config/mount/)
- [Docker official CLI directory](https://download.docker.com/mac/static/stable/aarch64/), [none network driver](https://docs.docker.com/engine/network/drivers/none/), [resource constraints](https://docs.docker.com/engine/containers/resource_constraints/), [container command](https://docs.docker.com/reference/cli/docker/container/run/)
- [Pinned Go image build source](https://github.com/docker-library/golang/tree/650cf2f338d22da87df8c773cfc88afa26699502/1.26/bookworm)

- [Colima pinned startup flags](https://github.com/abiosoft/colima/blob/v0.10.3/cmd/start.go)
