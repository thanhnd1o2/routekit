package router

import (
	"context"
	_ "embed"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/travel-app/routekit/internal/network"
	"github.com/travel-app/routekit/internal/profile"
	"github.com/travel-app/routekit/internal/service"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var (
	brandStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("78"))
	accentStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	titleStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Bold(true)
	stepStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	mutedStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	enabledStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
	disabledStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	focusStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	warningStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	inputStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("230")).Background(lipgloss.Color("237")).Padding(0, 1)
)

func stepTitle(title, step string) string {
	return titleStyle.Render(title) + " · " + stepStyle.Render(step)
}

//go:embed banner.txt
var fallbackBanner string

func loadBanner() string {
	home, e := os.UserHomeDir()
	if e != nil {
		return fallbackBanner
	}
	b, e := os.ReadFile(filepath.Join(home, ".config", "routekit", "banner.txt"))
	if e != nil || strings.TrimSpace(string(b)) == "" {
		return fallbackBanner
	}
	return string(b)
}

type screen int

const (
	home screen = iota
	profiles
	addHostname
	choosePath
	confirmProfile
	confirmDelete
	chooseDiscoveryMode
	chooseResolverScope
	enterDNS
	editProfileName
	profileDetail
	discoveringPath
	enterWildcardProbe
)

type model struct {
	manager                service.Manager
	names                  []string
	selected, mainSelected int
	text                   string
	busy                   bool
	current                screen
	input                  string
	domainSuffix           string
	candidates             []service.AddPreview
	preview                *service.AddPreview
	deleteID               string
	services               []string
	serviceIndex           int
	chooseInterface        bool
	interfaceSelected      bool
	discoveryMode          int
	scopeIndex             int
	wizardError            string
	manualDNS              string
	editingID              string
	editName               string
	width                  int
	spinner                int
	loadingService         string
	actionError            string
	notice                 string
	profileStates          map[string]bool
	profileSnapshots       map[string]network.Snapshot
	driftedProfiles        []string
	elevated               bool
	pendingDiscovery       func(model) tea.Cmd
	pendingProfileAction   string
}
type refreshed struct {
	text      string
	states    map[string]bool
	snapshots map[string]network.Snapshot
	drifted   []string
}
type syncDone struct{ errs []error }
type discovered struct {
	items []service.AddPreview
	err   error
}
type interfacesLoaded struct {
	services []string
	err      error
}
type spinnerTick time.Time
type sudoChecked struct{ cached bool }
type sudoResult struct{ err error }
type profileActionDone struct{ err error }

// checkSudoCmd asks whether sudo credentials are already cached. It never
// prompts; when they are missing the TUI suspends itself and runs "sudo -v",
// which lets macOS ask for the password in the real terminal.
func checkSudoCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return sudoChecked{cached: network.HasCachedSudo(ctx)}
	}
}

func sudoPromptCmd() tea.Cmd {
	return tea.ExecProcess(exec.Command("sudo", "-v"), func(err error) tea.Msg {
		return sudoResult{err: err}
	})
}

// profileActionCmd runs after sudo credentials have been verified. Unlike the
// initial sudo -v prompt, it intentionally does not suspend Bubble Tea: sudo
// uses the cached credential and the TUI remains visible while it works.
func (m model) profileActionCmd(id, action string) tea.Cmd {
	exe, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return profileActionDone{err: err} }
	}
	return func() tea.Msg {
		cmd := exec.Command("sudo", "-n", "--", exe, "--config", m.manager.ConfigPath, action, id)
		var output strings.Builder
		cmd.Stdout = &output
		cmd.Stderr = &output
		err := cmd.Run()
		if err != nil && output.Len() > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(output.String()))
		}
		return profileActionDone{err: err}
	}
}

func (m model) resumeProfileAction() (tea.Model, tea.Cmd) {
	if m.pendingProfileAction == "" {
		return m, nil
	}
	action := m.pendingProfileAction
	m.pendingProfileAction = ""
	if action == "sync" {
		return m, m.syncCmd()
	}
	if len(m.names) == 0 || m.selected >= len(m.names) {
		m.busy = false
		return m, nil
	}
	return m, m.profileActionCmd(m.names[m.selected], action)
}

func (m model) syncCmd() tea.Cmd {
	exe, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return syncDone{errs: []error{err}} }
	}
	return func() tea.Msg {
		cmd := exec.Command("sudo", "-n", "--", exe, "--config", m.manager.ConfigPath, "sync")
		var output strings.Builder
		cmd.Stdout = &output
		cmd.Stderr = &output
		err := cmd.Run()
		if err != nil {
			return syncDone{errs: []error{fmt.Errorf("%w: %s", err, strings.TrimSpace(output.String()))}}
		}
		return syncDone{}
	}
}

// withElevation enables or disables sudo-prefixed routing commands on the
// shared Darwin system while leaving all user-owned config writes untouched.
func (m model) withElevation(enabled bool) model {
	if d, ok := m.manager.System.(network.Darwin); ok {
		d.Elevate = enabled
		m.manager.System = d
	}
	m.elevated = enabled
	return m
}

// beginDiscovery defers a route-mutating lookup until sudo is confirmed.
// Credentials are re-checked every time so an expired timestamp prompts again
// instead of failing halfway through the wizard.
func (m model) beginDiscovery(next func(model) tea.Cmd) (tea.Model, tea.Cmd) {
	m.pendingDiscovery = next
	return m, checkSudoCmd()
}

func (m model) resumeDiscovery() (tea.Model, tea.Cmd) {
	if m.pendingDiscovery == nil {
		return m, nil
	}
	next := m.pendingDiscovery
	m.pendingDiscovery = nil
	return m, next(m)
}

func New(m service.Manager) tea.Model {
	names := []string{}
	for _, p := range m.Config.Profiles {
		names = append(names, p.ID)
	}
	return model{manager: m, names: names, profileStates: map[string]bool{}, profileSnapshots: map[string]network.Snapshot{}}
}
func (m model) profileService() profile.Service {
	return profile.Service{Store: profile.FileStore{Path: m.manager.ConfigPath}}
}
func (m model) Init() tea.Cmd { return m.refresh() }
func (m model) refresh() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, s, e := m.manager.Status(ctx)
		if e != nil {
			return refreshed{text: e.Error()}
		}
		out := ""
		states := map[string]bool{}
		snapshots := map[string]network.Snapshot{}
		for _, p := range m.manager.Config.Profiles {
			enabled := s.Profiles[p.ID].Enabled
			states[p.ID] = enabled
			if snapshot, err := m.manager.System.Discover(ctx, m.manager.Config.ServiceFor(p)); err == nil {
				snapshots[p.ID] = snapshot
			}
			state := "DISABLED"
			if enabled {
				state = "ENABLED"
			}
			out += p.Name + "  " + state + "\n"
		}
		drifted, _ := m.manager.DriftedProfiles(ctx)
		return refreshed{text: out, states: states, snapshots: snapshots, drifted: drifted}
	}
}
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = x.Width
	case refreshed:
		m.text = x.text
		m.busy = false
		if x.states != nil {
			m.profileStates = x.states
		}
		if x.snapshots != nil {
			m.profileSnapshots = x.snapshots
		}
		m.driftedProfiles = x.drifted
		if strings.Contains(x.text, "requires root") || strings.Contains(x.text, "routekit:") {
			m.actionError = x.text
		}
	case syncDone:
		m.busy = false
		if len(x.errs) > 0 {
			msgs := []string{}
			for _, e := range x.errs {
				msgs = append(msgs, e.Error())
			}
			m.actionError = strings.Join(msgs, "; ")
		} else {
			m.actionError = ""
			m.notice = ""
		}
		return m, m.refresh()
	case discovered:
		// A lookup can finish after the user cancelled its loading view. Ignore
		// that stale result instead of unexpectedly reopening the wizard.
		if m.current != discoveringPath || !m.busy {
			return m, nil
		}
		m.busy = false
		if x.err != nil {
			// Keep the user in the wizard. A failed DNS probe (for example due
			// to missing sudo privileges or an unreachable resolver) must not
			// look like the Add domain form disappeared.
			if strings.Contains(x.err.Error(), "has no DNS servers") {
				m.current = enterDNS
			} else {
				m.current = addHostname
			}
			m.chooseInterface = false
			m.wizardError = x.err.Error()
			return m, nil
		}
		m.wizardError = ""
		if m.domainSuffix != "" {
			for i := range x.items {
				x.items[i].Profile.Domains = []string{m.domainSuffix}
			}
		}
		m.candidates = x.items
		if len(x.items) == 1 {
			m.preview = &x.items[0]
			m.scopeIndex = 0
			m.current = chooseResolverScope
		} else {
			m.selected = 0
			m.current = choosePath
		}
	case sudoChecked:
		if !x.cached {
			return m.withElevation(false), sudoPromptCmd()
		}
		m = m.withElevation(true)
		if next, cmd := m.resumeDiscovery(); cmd != nil {
			return next, cmd
		}
		return m.resumeProfileAction()
	case sudoResult:
		if x.err != nil {
			m = m.withElevation(false)
			if m.pendingDiscovery == nil {
				if m.pendingProfileAction != "" {
					m.pendingProfileAction = ""
					m.busy = false
					m.actionError = "Sudo was not granted; enabling or disabling a profile requires it."
					return m, nil
				}
				// Entry-time check was declined; the user can still fill in the
				// form, and discovery will ask again only when it needs routes.
				m.wizardError = ""
				return m, nil
			}
			m.pendingDiscovery = nil
			m.busy = false
			m.loadingService = ""
			m.current = addHostname
			m.wizardError = "Sudo was not granted; verifying a network path needs it to add temporary routes."
			return m, nil
		}
		m.wizardError = ""
		m = m.withElevation(true)
		if next, cmd := m.resumeDiscovery(); cmd != nil {
			return next, cmd
		}
		return m.resumeProfileAction()
	case profileActionDone:
		m.busy = false
		if x.err != nil {
			m.actionError = x.err.Error()
			m.text = "Could not update profile: " + x.err.Error()
			return m, nil
		}
		m.actionError = ""
		return m, m.refresh()
	case interfacesLoaded:
		if x.err != nil {
			m.text = "Could not list interfaces: " + x.err.Error()
			return m, nil
		}
		m.services, m.serviceIndex, m.chooseInterface = x.services, 0, true
		m.current = addHostname
	case spinnerTick:
		if m.current == discoveringPath && m.busy {
			m.spinner = (m.spinner + 1) % 4
			return m, spinnerCmd()
		}
	case tea.MouseMsg:
		// Capture wheel input while the alternate screen is active so terminal
		// scrollback does not reveal blank rows above the fixed TUI frame.
		if x.Button == tea.MouseButtonWheelUp {
			return m.key(tea.KeyMsg{Type: tea.KeyUp})
		}
		if x.Button == tea.MouseButtonWheelDown {
			return m.key(tea.KeyMsg{Type: tea.KeyDown})
		}
	case tea.KeyMsg:
		return m.key(x)
	}
	return m, nil
}
func (m model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Cancellation must remain responsive while a background DNS lookup runs.
	if m.current == discoveringPath && k.String() == "esc" {
		m.busy = false
		m.loadingService = ""
		m.current = chooseDiscoveryMode
		return m, nil
	}
	if m.busy {
		return m, nil
	}
	if k.String() == "q" || k.String() == "ctrl+c" {
		return m, tea.Quit
	}
	switch m.current {
	case home:
		return m.homeKey(k)
	case profiles:
		return m.profileKey(k)
	case addHostname:
		return m.hostnameKey(k)
	case choosePath:
		return m.pathKey(k)
	case confirmProfile:
		return m.confirmKey(k)
	case confirmDelete:
		return m.deleteKey(k)
	case chooseDiscoveryMode:
		return m.discoveryModeKey(k)
	case chooseResolverScope:
		return m.scopeKey(k)
	case enterDNS:
		return m.dnsKey(k)
	case editProfileName:
		return m.editNameKey(k)
	case profileDetail:
		return m.detailKey(k)
	case enterWildcardProbe:
		return m.wildcardProbeKey(k)
	case discoveringPath:
		return m, nil
	}
	return m, nil
}
func (m model) homeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := 2
	switch k.String() {
	case "up", "k":
		if m.mainSelected > 0 {
			m.mainSelected--
		}
	case "down", "j":
		if m.mainSelected < items-1 {
			m.mainSelected++
		}
	case "enter":
		switch m.mainSelected {
		case 0:
			m.notice = ""
			m.current = profiles
		case 1:
			m.current = addHostname
			m.input = ""
			m.domainSuffix = ""
			m.interfaceSelected = false
			m.wizardError = ""
			return m, checkSudoCmd()
		}
	}
	return m, nil
}
func (m model) profileKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "a", "A":
		m.current = addHostname
		m.input = ""
		m.domainSuffix = ""
		m.interfaceSelected = false
		m.wizardError = ""
		return m, checkSudoCmd()
	case "esc":
		m.current = home
		m.wizardError = ""
	case "up", "k":
		m.notice = ""
		if m.selected > 0 {
			m.selected--
		}
	case "down", "j":
		m.notice = ""
		if m.selected < len(m.names)-1 {
			m.selected++
		}
	case "r", "R":
		m.notice = ""
		return m, m.refresh()
	case "s", "S":
		if len(m.driftedProfiles) == 0 {
			return m, nil
		}
		m.busy = true
		m.actionError = ""
		m.pendingProfileAction = "sync"
		return m, checkSudoCmd()
	case "d", "D":
		if len(m.names) == 0 {
			return m, nil
		}
		id := m.names[m.selected]
		if m.profileStates[id] {
			m.current = profiles
			m.notice = "Disable this profile before deleting it. Press Space to disable."
			return m, nil
		}
		m.notice = ""
		m.deleteID = id
		m.current = confirmDelete
	case "e", "E":
		m.notice = ""
		if len(m.names) == 0 {
			return m, nil
		}
		profile := m.manager.Config.Profiles[m.selected]
		m.editingID, m.editName = profile.ID, profile.Name
		m.current = editProfileName
	case "enter":
		m.notice = ""
		if len(m.names) > 0 {
			m.current = profileDetail
		}
	case " ":
		m.actionError = ""
		m.notice = ""
		if len(m.names) == 0 {
			return m, nil
		}
		id := m.names[m.selected]
		action := "enable"
		if m.profileStates[id] {
			action = "disable"
		}
		m.busy = true
		m.pendingProfileAction = action
		return m, checkSudoCmd()
	}
	return m, nil
}
func (m model) detailKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.current = profiles
	case "e":
		return m.profileKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	case "d":
		return m.profileKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	case " ":
		return m.profileKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" ")})
	}
	return m, nil
}
func (m model) editNameKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.current = profiles
		m.editingID = ""
		m.notice = ""
	case "backspace":
		if len(m.editName) > 0 {
			m.editName = m.editName[:len(m.editName)-1]
		}
	case "enter":
		name := strings.TrimSpace(m.editName)
		if name == "" {
			m.text = "Profile name cannot be empty"
			return m, nil
		}
		updated, err := m.profileService().Rename(m.manager.Config, m.editingID, name)
		if err != nil {
			m.text = "Could not rename profile: " + err.Error()
		} else {
			m.manager.Config = updated
			m.text = "Renamed profile: " + name
		}
		m.editingID = ""
		m.current = profiles
		m.notice = ""
	default:
		if k.Paste {
			m.editName = strings.TrimSpace(string(k.Runes))
		} else if v := k.String(); len(v) == 1 {
			m.editName += v
		}
	}
	return m, nil
}
func (m model) deleteKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "n":
		m.deleteID = ""
		m.current = profiles
		m.notice = ""
	case "y", "enter":
		updated, err := m.profileService().Delete(m.manager.Config, m.deleteID)
		if err != nil {
			m.text = "Could not delete profile: " + err.Error()
		} else {
			m.manager.Config = updated
			m.names = m.names[:0]
			for _, profile := range updated.Profiles {
				m.names = append(m.names, profile.ID)
			}
			if m.selected >= len(m.names) && m.selected > 0 {
				m.selected--
			}
			m.text = "Deleted profile: " + m.deleteID
		}
		delete(m.profileStates, m.deleteID)
		m.deleteID = ""
		m.current = profiles
		m.notice = ""
		return m, m.refresh()
	}
	return m, nil
}
func (m model) hostnameKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	// After an automatic lookup fails, let the advertised I shortcut open the
	// service picker without making the user re-enter the hostname.
	if m.wizardError != "" && (k.String() == "i" || k.String() == "I") {
		m.wizardError = ""
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			services, err := m.manager.System.ListServices(ctx)
			return interfacesLoaded{services: services, err: err}
		}
	}
	if m.chooseInterface {
		switch k.String() {
		case "up", "k":
			if m.serviceIndex > 0 {
				m.serviceIndex--
			}
		case "down", "j":
			if m.serviceIndex < len(m.services)-1 {
				m.serviceIndex++
			}
		case "esc":
			m.chooseInterface = false
			m.interfaceSelected = false
		case "enter":
			m.chooseInterface = false
			m.interfaceSelected = true
			host, serviceName := m.input, m.services[m.serviceIndex]
			m.busy = true
			m.current = discoveringPath
			m.loadingService = serviceName
			return m.beginDiscovery(func(mm model) tea.Cmd {
				lookupCmd := func() tea.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					item, e := mm.manager.PreviewDomain(ctx, host, serviceName)
					if e != nil {
						return discovered{err: e}
					}
					return discovered{items: []service.AddPreview{item}}
				}
				return tea.Batch(lookupCmd, spinnerCmd())
			})
		}
		return m, nil
	}
	switch k.String() {
	case "esc":
		m.current = home
	case "backspace":
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
	case "enter":
		if strings.TrimSpace(m.input) != "" {
			m.input = normalizeHostnamePaste(m.input)
			m.domainSuffix = ""
			if strings.HasPrefix(m.input, "*.") {
				m.domainSuffix = strings.TrimPrefix(m.input, "*.")
				m.input = ""
				m.current = enterWildcardProbe
				return m, nil
			}
			m.discoveryMode = 0
			m.wizardError = ""
			m.current = chooseDiscoveryMode
		}
	default:
		if k.Paste {
			// Terminals send bracketed paste as one KeyMsg. Normalize it so users
			// can paste a hostname, a URL, or text copied with a trailing newline.
			m.input = normalizeHostnamePaste(string(k.Runes))
		} else if v := k.String(); len(v) == 1 && !strings.ContainsAny(v, " \t") {
			m.input += v
		}
	}
	return m, nil
}

func (m model) wildcardProbeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.domainSuffix = ""
		m.current = addHostname
	case "backspace":
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
	case "enter":
		probe := normalizeHostnamePaste(m.input)
		if !strings.HasSuffix(probe, "."+m.domainSuffix) {
			m.wizardError = "Enter a hostname under " + m.domainSuffix + "."
			return m, nil
		}
		m.input = probe
		m.wizardError = ""
		m.discoveryMode = 0
		m.current = chooseDiscoveryMode
	default:
		if k.Paste {
			m.input = normalizeHostnamePaste(string(k.Runes))
		} else if v := k.String(); len(v) == 1 && !strings.ContainsAny(v, " \t") {
			m.input += v
		}
	}
	return m, nil
}
func normalizeHostnamePaste(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "https://")
	value = strings.TrimPrefix(value, "http://")
	value = strings.TrimSuffix(strings.Split(value, "/")[0], ".")
	return strings.ToLower(value)
}
func (m model) discoveryModeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "up", "k":
		if m.discoveryMode > 0 {
			m.discoveryMode--
		}
	case "down", "j":
		if m.discoveryMode < 1 {
			m.discoveryMode++
		}
	case "esc":
		m.current = addHostname
	case "enter":
		if m.discoveryMode == 1 {
			return m, func() tea.Msg {
				services, err := m.manager.System.ListServices(context.Background())
				return interfacesLoaded{services, err}
			}
		}
		m.busy = true
		m.current = discoveringPath
		m.loadingService = ""
		host := m.input
		return m.beginDiscovery(func(mm model) tea.Cmd {
			findCmd := func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				items, e := mm.manager.DiscoverDomain(ctx, host)
				return discovered{items, e}
			}
			return tea.Batch(findCmd, spinnerCmd())
		})
	}
	return m, nil
}
func (m model) pathKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.current = addHostname
	case "up", "k":
		if m.selected > 0 {
			m.selected--
		}
	case "down", "j":
		if m.selected < len(m.candidates)-1 {
			m.selected++
		}
	case "enter":
		m.preview = &m.candidates[m.selected]
		m.scopeIndex = 0
		m.current = chooseResolverScope
	}
	return m, nil
}
func (m model) scopeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "up", "k":
		if m.scopeIndex > 0 {
			m.scopeIndex--
		}
	case "down", "j":
		if m.scopeIndex < 1 {
			m.scopeIndex++
		}
	case "esc":
		m.current = choosePath
	case "enter":
		if m.scopeIndex == 0 && m.domainSuffix == "" {
			host := m.preview.Profile.Probes[0]
			m.preview.Profile.Domains = []string{host}
		}
		m.current = confirmProfile
	}
	return m, nil
}
func (m model) dnsKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.current = addHostname
	case "backspace":
		if len(m.manualDNS) > 0 {
			m.manualDNS = m.manualDNS[:len(m.manualDNS)-1]
		}
	case "enter":
		if strings.TrimSpace(m.manualDNS) == "" {
			return m, nil
		}
		if !m.interfaceSelected || len(m.services) == 0 {
			m.wizardError = "Choose an interface before entering DNS."
			m.current = addHostname
			return m, nil
		}
		host, serviceName := m.input, m.services[m.serviceIndex]
		dns := strings.FieldsFunc(m.manualDNS, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })
		m.busy = true
		m.current = discoveringPath
		m.loadingService = serviceName
		return m.beginDiscovery(func(mm model) tea.Cmd {
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				item, e := mm.manager.PreviewDomainWithDNS(ctx, host, serviceName, dns)
				if e != nil {
					return discovered{err: e}
				}
				return discovered{items: []service.AddPreview{item}}
			}
		})
	default:
		if k.Paste {
			m.manualDNS = strings.TrimSpace(string(k.Runes))
		} else if v := k.String(); len(v) == 1 {
			m.manualDNS += v
		}
	}
	return m, nil
}
func (m model) confirmKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "n":
		m.current = home
		m.preview = nil
	case "y", "enter":
		p := m.preview.Profile
		if _, exists := m.manager.Config.Profile(p.ID); exists {
			m.text = "Profile already exists: " + p.ID
		} else {
			updated, e := m.profileService().Create(m.manager.Config, p)
			if e != nil {
				m.text = "Could not save profile: " + e.Error()
			} else {
				m.manager.Config = updated
				m.names = m.names[:0]
				for i, profile := range updated.Profiles {
					m.names = append(m.names, profile.ID)
					if profile.ID == p.ID {
						m.selected = i
					}
				}
				m.text = "Created profile: " + p.ID
			}
		}
		m.preview = nil
		m.current = profiles
	}
	return m, nil
}
func (m model) View() string {
	style := lipgloss.NewStyle().Padding(1, 2)
	var body string
	switch m.current {
	case home:
		body = m.homeView()
	case profiles:
		body = m.profilesView()
	case profileDetail:
		body = m.detailView()
	case addHostname:
		if m.chooseInterface {
			body = m.interfacePickerView()
		} else {
			errorText := ""
			if m.wizardError != "" {
				errorText = "\n\n" + warningStyle.Render("Could not verify this network path") + "\n" + mutedStyle.Render(m.wizardError) + "\n" + mutedStyle.Render("Press I to choose another interface, or Enter to try again.")
			}
			body = stepTitle("Add domain", "Step 1 of 4") + "\n\n" + mutedStyle.Render("Enter the internal hostname you want to reach.") + "\n\nHostname\n" + inputStyle.Render("> "+m.input) + errorText + "\n\n" + mutedStyle.Render("Paste is supported · Enter continue · Esc cancel")
		}
	case enterWildcardProbe:
		errorText := ""
		if m.wizardError != "" {
			errorText = "\n\n" + warningStyle.Render(m.wizardError)
		}
		body = stepTitle("Wildcard domain", "Step 1 of 4") + "\n\n" + mutedStyle.Render("Enter a real hostname to verify the path for *."+m.domainSuffix+".") + "\n\nProbe hostname\n" + inputStyle.Render("> "+m.input) + errorText + "\n\n" + mutedStyle.Render("Example: api."+m.domainSuffix+" · Enter continue · Esc back")
	case chooseDiscoveryMode:
		options := []string{"Find automatically", "Choose an interface"}
		body = titleStyle.Render("How should RouteKit find the network path?") + "\n\n"
		for i, opt := range options {
			prefix := "  "
			if i == m.discoveryMode {
				prefix = "➤ "
				opt = focusStyle.Render(opt)
			}
			body += prefix + opt + "\n\n"
		}
		body += mutedStyle.Render("↑↓ Select · Enter continue · Esc back")
	case choosePath:
		body = m.pathView()
	case chooseResolverScope:
		body = m.scopeView()
	case discoveringPath:
		frames := []string{"⠋", "⠙", "⠹", "⠸"}
		title := "Finding a network path…"
		detail := "RouteKit is checking active interfaces and their DNS settings."
		if m.loadingService != "" {
			title = "Checking " + m.loadingService + "…"
			detail = "RouteKit is resolving DNS through this service's gateway."
		}
		body = accentStyle.Render(frames[m.spinner]+" "+title) + "\n\n" + mutedStyle.Render(detail) + "\n" + mutedStyle.Render("DNS requests are verified through the selected interface.") + "\n\n" + mutedStyle.Render("Esc cancel")
	case enterDNS:
		body = stepTitle("DNS server needed", "Step 2 of 4") + "\n\n" + mutedStyle.Render("This network service has no DNS configured by macOS.") + "\nEnter an internal DNS server to try through the selected interface.\n\nDNS server(s)\n" + inputStyle.Render("> "+m.manualDNS) + "\n\n" + mutedStyle.Render("Separate addresses with commas · Paste is supported · Enter continue · Esc back")
	case editProfileName:
		body = accentStyle.Render("Rename profile") + "\n\n" + mutedStyle.Render("Profile ID: "+m.editingID) + "\n\nName\n" + inputStyle.Render("> "+m.editName) + "\n\n" + mutedStyle.Render("Paste is supported · Enter save · Esc cancel")
	case confirmProfile:
		body = m.confirmView()
	case confirmDelete:
		body = fmt.Sprintf("Delete profile?\n\n%s\n\nThis only removes the profile configuration.\nEnabled profiles must be disabled before deletion.\n\nY / Enter delete   N / Esc cancel", m.deleteID)
	}
	return style.Render(body)
}
func spinnerCmd() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg { return spinnerTick(t) })
}
func (m model) interfacePickerView() string {
	var b strings.Builder
	b.WriteString(stepTitle("Choose a network interface", "Step 2 of 4") + "\n\n")
	for i, s := range m.services {
		prefix := "  "
		if i == m.serviceIndex {
			prefix = "➤ "
			s = focusStyle.Render(s)
		}
		b.WriteString(prefix + s + "\n")
	}
	b.WriteString("\n" + mutedStyle.Render("↑↓ Select | Enter use interface | Esc auto-detect"))
	return b.String()
}
func (m model) scopeView() string {
	host := m.preview.Profile.Probes[0]
	parent := m.preview.Profile.Domains[0]
	items := []string{"This hostname only · " + host, "All names under " + parent}
	var b strings.Builder
	b.WriteString(stepTitle("Choose which names use internal DNS", "Step 3 of 4") + "\n\n")
	for i, item := range items {
		prefix := "  "
		if i == m.scopeIndex {
			prefix = "➤ "
			item = focusStyle.Render(item)
		}
		b.WriteString(prefix + item + "\n\n")
	}
	b.WriteString(mutedStyle.Render("↑↓ Select · Enter continue · Esc back"))
	return b.String()
}
func bannerHeader() string {
	lines := strings.Split(strings.TrimRight(loadBanner(), "\n"), "\n")
	var b strings.Builder
	for _, l := range lines[:len(lines)-1] {
		b.WriteString(brandStyle.Render(l) + "\n")
	}
	b.WriteString(mutedStyle.Render(lines[len(lines)-1]) + "\n\n")
	return b.String()
}
func (m model) homeView() string {
	labels := []string{"Profiles", "Add domain"}
	var b strings.Builder
	b.WriteString(bannerHeader())
	for i, label := range labels {
		p := "  "
		if i == m.mainSelected {
			p = "➤ "
			label = focusStyle.Render(label)
		}
		b.WriteString(fmt.Sprintf("%s%d. %s\n", p, i+1, label))
	}
	b.WriteString("\n" + mutedStyle.Render("↑↓ Select  |  Enter Open  |  Q Quit"))
	return b.String()
}
func (m model) profilesView() string {
	var b strings.Builder
	b.WriteString(bannerHeader() + accentStyle.Render("Profiles") + mutedStyle.Render(fmt.Sprintf(" · %d total", len(m.manager.Config.Profiles))) + "\n")
	b.WriteString(mutedStyle.Render("Manage split DNS and private backend routes.") + "\n\n")
	if m.notice != "" {
		b.WriteString(warningStyle.Render("! "+m.notice) + "\n\n")
	}
	if len(m.driftedProfiles) > 0 {
		b.WriteString(warningStyle.Render("⚠  Some routes are missing — RouteKit is not working correctly.") + "\n")
		b.WriteString(mutedStyle.Render("  Press S to restore all routes, or R to recheck.") + "\n\n")
	}
	if len(m.manager.Config.Profiles) == 0 {
		b.WriteString(accentStyle.Render("No profiles yet.") + "\n\n")
		b.WriteString(mutedStyle.Render("Add a domain to find a network path, resolve DNS, and propose safe routes.") + "\n")
		b.WriteString("\n" + mutedStyle.Render("A Add domain | Esc back"))
		return b.String()
	}
	for i, p := range m.manager.Config.Profiles {
		isSelected := i == m.selected
		enabled := m.profileStates[p.ID]
		symbol := "○"
		status := disabledStyle.Render("DISABLED")
		if enabled {
			symbol = "●"
			status = enabledStyle.Render("ENABLED")
		}
		prefix := "  "
		name := fmt.Sprintf("%-27s", p.Name)
		if isSelected {
			prefix = "➤ "
			name = focusStyle.Render(name)
		}
		service := m.manager.Config.ServiceFor(p)
		path := service + " · unavailable"
		if snap, ok := m.profileSnapshots[p.ID]; ok {
			path = fmt.Sprintf("%s · %s · %s · gateway %s", service, snap.Interface, snap.IPv4, snap.Gateway)
		}
		row := fmt.Sprintf("%s%s %s %s\n    %s → %s", prefix, symbol, name, status, mutedStyle.Render(p.Domains[0]), mutedStyle.Render(path))
		b.WriteString(row + "\n")
	}
	b.WriteString("\n" + mutedStyle.Render("↑↓ Select | Enter details | Space toggle | A add | E rename | D delete | S sync | Esc back"))
	return b.String()
}
func (m model) detailView() string {
	if len(m.names) == 0 {
		return "No profile selected"
	}
	p := m.manager.Config.Profiles[m.selected]
	enabled := m.profileStates[p.ID]
	status := disabledStyle.Render("DISABLED")
	if enabled {
		status = enabledStyle.Render("ENABLED")
	}
	var b strings.Builder
	b.WriteString(accentStyle.Render(p.Name) + "  " + status + "\n\n")
	b.WriteString(mutedStyle.Render("Domain") + "\n  " + p.Domains[0] + "\n\n")
	b.WriteString(mutedStyle.Render("Network path") + "\n  " + m.manager.Config.ServiceFor(p) + "\n\n")
	b.WriteString(mutedStyle.Render("DNS") + "\n")
	for _, dns := range p.DNSServers {
		b.WriteString("  " + dns + "\n")
	}
	b.WriteString("\n" + mutedStyle.Render("Routes") + "\n")
	for _, route := range p.Routes {
		b.WriteString("  " + route + "\n")
	}
	action := "Enable"
	if enabled {
		action = "Disable"
	}
	if m.actionError != "" {
		b.WriteString("\n\n" + warningStyle.Render("Action failed") + "\n" + mutedStyle.Render(m.actionError))
	}
	b.WriteString("\n\n" + mutedStyle.Render("Space "+action+" | E Rename | D Delete | Esc Back"))
	return b.String()
}
func (m model) pathView() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("More than one network path works") + "\n\n")
	for i, p := range m.candidates {
		prefix := "  "
		service := p.Snapshot.Service
		if i == m.selected {
			prefix = "➤ "
			service = focusStyle.Render(service)
		}
		b.WriteString(fmt.Sprintf("%s%s · %s · gateway %s\n", prefix, service, p.Snapshot.Interface, p.Snapshot.Gateway))
	}
	b.WriteString("\n" + mutedStyle.Render("↑↓ Select | Enter continue | Esc back"))
	return b.String()
}
func (m model) confirmView() string {
	p := m.preview
	return stepTitle("Ready to create profile", "Step 4 of 4") + fmt.Sprintf("\n\n%s\n%s\n\n%s\n  %s · %s\n  Gateway %s\n\n%s\n  Send %s to %s\n\n%s\n  Route %d resolved address(es) through %s\n  %s\n\n%s", mutedStyle.Render("Name"), p.Profile.Name, mutedStyle.Render("Network path"), p.Snapshot.Service, p.Snapshot.Interface, p.Snapshot.Gateway, mutedStyle.Render("DNS"), p.Profile.Domains[0], strings.Join(p.Profile.DNSServers, ", "), mutedStyle.Render("Traffic"), len(p.Profile.Routes), p.Snapshot.Service, strings.Join(p.Profile.Routes, ", "), mutedStyle.Render("Enter create profile | Esc cancel"))
}
