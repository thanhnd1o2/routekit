package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/travel-app/routekit/internal/config"
	"github.com/travel-app/routekit/internal/network"
	"github.com/travel-app/routekit/internal/profile"
	"github.com/travel-app/routekit/internal/router"
	"github.com/travel-app/routekit/internal/service"
	"github.com/travel-app/routekit/internal/state"
	"os"
	"os/exec"
	"strings"
	"time"
)

func statePath() string {
	// State records machine-wide routes and resolvers. Both the user-owned TUI
	// and its sudo child must read the same file, otherwise a successful enable
	// is invisible after the TUI redraws.
	return "/var/db/routekit/state.json"
}
func usage() {
	fmt.Fprint(os.Stderr, "Usage: routekit [--config path] <status|list-profiles|enable|disable|add|tui> [arguments]\n\nAdd: routekit [--config path] add --id ID --name NAME --domain SUFFIX --dns IP[,IP] --route CIDR[,CIDR] --probe HOST [--service SERVICE] [--dry-run]\n")
}
func main() {
	configPath := flag.String("config", config.DefaultPath(), "profile configuration path")
	jsonOut := flag.Bool("json", false, "emit JSON")
	dry := flag.Bool("dry-run", false, "preview only")
	flag.Parse()
	args := flag.Args()
	command := "tui"
	if len(args) > 0 {
		command = args[0]
		args = args[1:]
	}
	// enable, disable, and sync mutate the routing table and /etc/resolver.
	// Re-run ourselves through sudo so the user only authenticates once,
	// instead of having to remember to prefix the command with sudo.
	if (command == "enable" || command == "disable" || command == "sync") && os.Geteuid() != 0 {
		exe, e := os.Executable()
		if e != nil {
			fatal(e)
		}
		child := []string{"--", exe, "--config", *configPath}
		if *dry {
			child = append(child, "--dry-run")
		}
		child = append(child, command)
		child = append(child, args...)
		cmd := exec.Command("sudo", child...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if e := cmd.Run(); e != nil {
			if exit, ok := e.(*exec.ExitError); ok {
				os.Exit(exit.ExitCode())
			}
			fatal(e)
		}
		return
	}
	c, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "routekit:", err)
		os.Exit(2)
	}
	m := service.Manager{Config: c, ConfigPath: *configPath, StatePath: statePath(), System: network.Darwin{}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch command {
	case "add":
		added, e := addProfile(c, args)
		if e != nil {
			fatal(e)
		}
		if *dry {
			emit(*jsonOut, added)
			return
		}
		added, e = (profile.Service{Store: profile.FileStore{Path: *configPath}}).Create(c, added.Profiles[len(added.Profiles)-1])
		if e != nil {
			fatal(e)
		}
		created, _ := added.Profile(added.Profiles[len(added.Profiles)-1].ID)
		if *jsonOut {
			emit(true, created)
		} else {
			fmt.Printf("Added profile: %s\n", created.ID)
		}
	case "list-profiles":
		emit(*jsonOut, c.Profiles)
	case "status":
		snap, s, e := m.Status(ctx)
		if e != nil {
			fatal(e)
		}
		emit(*jsonOut, struct {
			Snapshot network.Snapshot `json:"snapshot"`
			Profiles any              `json:"profiles"`
		}{snap, s.Profiles})
	case "enable", "disable":
		if len(args) != 1 {
			usage()
			os.Exit(2)
		}
		if command == "enable" {
			err = m.Enable(ctx, args[0], *dry)
		} else {
			err = m.Disable(ctx, args[0], *dry)
		}
		if err != nil {
			fatal(err)
		}
		if *dry {
			fmt.Println("Dry run successful; no changes made.")
		} else {
			fmt.Printf("%s: %s\n", command, args[0])
		}
	case "sync":
		synced, errs := m.Sync(ctx, *dry)
		if *dry {
			fmt.Println("Dry run successful; no changes made.")
			return
		}
		for _, id := range synced {
			fmt.Printf("sync: %s\n", id)
		}
		if len(errs) > 0 {
			for _, e := range errs {
				fmt.Fprintln(os.Stderr, "routekit:", e)
			}
			os.Exit(1)
		}
		if len(synced) == 0 {
			fmt.Println("sync: nothing to sync")
		}
	case "tui":
		if *jsonOut {
			fatal(fmt.Errorf("--json cannot be used with tui"))
		}
		if _, e := tea.NewProgram(router.New(m), tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); e != nil {
			fatal(e)
		}
	default:
		usage()
		os.Exit(2)
	}
}

func addProfile(c config.Config, args []string) (config.Config, error) {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	id := fs.String("id", "", "unique profile ID")
	name := fs.String("name", "", "display name")
	domain := fs.String("domain", "", "resolver suffix")
	dns := fs.String("dns", "", "comma-separated DNS server IPs")
	routes := fs.String("route", "", "comma-separated backend CIDRs")
	probe := fs.String("probe", "", "hostname to test")
	serviceName := fs.String("service", "", "macOS network service (required)")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	split := func(value string) []string {
		if value == "" {
			return nil
		}
		out := []string{}
		for _, part := range strings.Split(value, ",") {
			if value = strings.TrimSpace(part); value != "" {
				out = append(out, value)
			}
		}
		return out
	}
	p := config.Profile{ID: *id, Name: *name, NetworkService: *serviceName, Domains: split(*domain), DNSServers: split(*dns), Routes: split(*routes), Probes: split(*probe)}
	if _, exists := c.Profile(p.ID); exists {
		return c, fmt.Errorf("profile %q already exists", p.ID)
	}
	c.Profiles = append(c.Profiles, p)
	c.Normalize()
	if err := c.Validate(); err != nil {
		return c, err
	}
	return c, nil
}
func stateLoad(path string) (state.State, error) { return state.Load(path) }
func emit(jsonOut bool, v any) {
	if jsonOut {
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
		return
	}
	fmt.Printf("%+v\n", v)
}
func fatal(err error) { fmt.Fprintln(os.Stderr, "routekit:", err); os.Exit(1) }
