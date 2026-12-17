# RouteKit

RouteKit is a macOS CLI and TUI for sending selected internal DNS suffixes and backend routes through a chosen macOS network service, while leaving Wi-Fi as the default route.

## Build

```sh
make test build
```

The compiled binary is `./routekit`.

### Homebrew

RouteKit is distributed through the project's Homebrew tap, rather than
`homebrew/core`.

```sh
brew tap thanhnd1o2/tap
brew trust thanhnd1o2/tap
brew install thanhnd1o2/tap/routekit
```

`brew trust` is required by Homebrew 7+ before it loads Formulae from a
third-party tap. Review the tap's Formula before confirming that prompt.

Install it for the current user:

```sh
./install.sh
```

This installs `routekit` to `~/.local/bin` without sudo. If that directory is
not already on your `PATH`, add it to your shell configuration before running
`routekit` from another directory. To use another destination, set
`ROUTEKIT_INSTALL_DIR`, for example:

```sh
ROUTEKIT_INSTALL_DIR="$HOME/bin" ./install.sh
```

Uninstall the user-installed binary:

```sh
./uninstall.sh
```

This removes only the binary from `~/.local/bin`. Your profile configuration
and RouteKit runtime state are preserved. Use `ROUTEKIT_INSTALL_DIR` with the
same custom destination used for installation when applicable.

Developer checks:

```sh
make fmt
make vet
make test
make build
```

## Configuration

RouteKit stores user-owned profile configuration at:

```text
~/.config/routekit/profiles.yaml
```

The file and its parent directory are created automatically on the first non-root run. Do not run `add` or the TUI with `sudo`; doing so can make the configuration root-owned.

Profiles select a **macOS network service**, rather than a fixed BSD interface such as `en14`. When a profile is enabled, RouteKit discovers the service's current interface and IPv4 gateway. This remains reliable when interface names or DHCP information change.

```yaml
trustedDns: []
profiles:
  - id: internal-git
    name: Internal Git
    networkService: Corporate VPN
    domains: [git.internal.example]
    dnsServers: [10.0.25.28]
    routes: [10.212.0.0/16]
    probes: [git.internal.example]
```

Use the exact service name shown by:

```sh
networksetup -listallnetworkservices
```

The service must have an active IPv4 address and gateway before a profile can be enabled.

### Profile fields

| Field | Description |
| --- | --- |
| `id` | Unique lowercase identifier containing letters, digits, and hyphens. |
| `name` | Display name shown in the TUI. |
| `networkService` | macOS network service used for DNS and backend routes. |
| `domains` | DNS suffixes written to `/etc/resolver`. A wildcard such as `*.example.internal` is stored as `example.internal`. |
| `dnsServers` | Internal IPv4 DNS servers for the suffixes. |
| `routes` | Backend CIDRs or host routes that must use the selected service. Default routes are rejected. |
| `probes` | Concrete hostnames used to validate DNS and discover backend addresses. |

## Commands

```sh
./routekit                         # interactive TUI
./routekit list-profiles
./routekit status
./routekit enable internal-git
./routekit disable internal-git
./routekit --dry-run enable internal-git
```

`status` and `list-profiles` are read-only. `enable` and `disable` update `/etc/resolver` and the routing table, so RouteKit invokes `sudo` automatically when required. The TUI requests sudo only for operations that add or remove routes; RouteKit never stores your password.

## Create a profile

The TUI is the recommended way to create a profile. It asks for a hostname, validates the selected network path, resolves it through the selected service, and proposes safe routes.

You can also create one from the CLI. Configuration remains user-owned, so this command does not require `sudo`:

```sh
./routekit add \
  --id internal-git \
  --name "Internal Git" \
  --domain git.internal.example \
  --dns 10.20.0.53,10.20.0.54 \
  --route 10.30.0.0/16 \
  --probe git.internal.example \
  --service "Corporate VPN"
```

Preview and validate an entry without writing it:

```sh
./routekit --dry-run add \
  --id internal-git \
  --name "Internal Git" \
  --domain git.internal.example \
  --dns 10.20.0.53 \
  --route 10.30.0.0/16 \
  --probe git.internal.example \
  --service "Corporate VPN"
```

## How enable and disable work

When enabled, RouteKit:

1. Discovers the chosen service's active interface and gateway.
2. Adds host routes for the profile's DNS servers through that gateway.
3. Writes RouteKit-managed resolver files under `/etc/resolver`.
4. Adds the profile's backend routes through that gateway.

DNS host routes are shared by enabled profiles that use the same DNS server and network path. Disabling a profile keeps a shared DNS route while any other enabled profile still needs it.

RouteKit records enabled resources in:

```text
/var/db/routekit/state.json
```

Resolver files include a RouteKit ownership marker. RouteKit will not overwrite an existing resolver file that it does not own.

Routes created with `route` are runtime-only. After a reboot, DHCP change, service reconnection, or manual route change, rerun `enable` for any affected profile. Enable is idempotent and reconciles missing or incorrect DNS routes with the current service gateway/interface.

## Troubleshooting

Check the current route for an internal DNS server or backend address:

```sh
route -n get 10.0.25.28
route -n get 10.212.0.10
```

For a profile using `AX88179B 2`, the result should show its current gateway and interface, for example:

```text
gateway: 10.1.136.1
interface: en14
```

Test an internal DNS server directly:

```sh
dig @10.0.25.28 git.internal.example A
```

If the configuration directory was accidentally created as root, restore ownership before using the TUI or `add`:

```sh
sudo chown -R "$USER":staff ~/.config/routekit
```
