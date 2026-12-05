package desktop

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/huangzheng2016/pvm/internal/exit"
)

// Split routing rules and the settings of one exit.

// RouteRule is one split rule. Rules match in order; the first match
// decides, and unmatched traffic takes the VM's route.
type RouteRule struct {
	Type    string `json:"type"` // domain-suffix, domain-prefix, domain-keyword or cidr
	Pattern string `json:"pattern"`
	Action  string `json:"action"` // direct, proxy or internal
	Exit    string `json:"exit"`   // proxy: an exit or noexit
	DNS     string `json:"dns"`    // internal: a resolver, or "" for the host's
}

func (a *App) RouteRules() ([]RouteRule, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	var v struct {
		Rules []RouteRule `json:"rules"`
	}
	if err := a.daemon.Get("/v1/routes", &v); err != nil {
		return nil, err
	}
	if v.Rules == nil {
		v.Rules = []RouteRule{}
	}
	return v.Rules, nil
}

var ruleTypes = []string{"domain-suffix", "domain-prefix", "domain-keyword", "cidr"}

func (a *App) checkRule(r RouteRule) error {
	if !slices.Contains(ruleTypes, r.Type) {
		return fmt.Errorf("unknown match type %q", r.Type)
	}
	if r.Pattern == "" || strings.ContainsAny(r.Pattern, " \t\n,") {
		return fmt.Errorf("%q is not a pattern", r.Pattern)
	}
	if r.Type == "cidr" {
		if _, _, err := net.ParseCIDR(r.Pattern); err != nil {
			return fmt.Errorf("%q is not a CIDR such as 10.0.0.0/8", r.Pattern)
		}
	}
	switch r.Action {
	case "direct":
	case "proxy":
		if r.Exit != exit.RouteNoExit {
			if err := a.checkVia(r.Exit, false); err != nil {
				return err
			}
			if r.Exit == exit.RouteDirect {
				return errors.New("a proxy rule goes through an exit or noexit; use a direct rule for direct")
			}
		}
	case "internal":
		if r.Type == "cidr" {
			return errors.New("internal rules match domains, not addresses")
		}
		if strings.ContainsAny(r.DNS, " \t\n") {
			return fmt.Errorf("%q is not a resolver", r.DNS)
		}
	default:
		return fmt.Errorf("unknown action %q", r.Action)
	}
	return nil
}

func ruleArgv(r RouteRule) []string {
	argv := []string{"route", "add", r.Action, "--" + r.Type, r.Pattern}
	switch r.Action {
	case "proxy":
		argv = append(argv, "--via", r.Exit)
	case "internal":
		if r.DNS != "" {
			argv = append(argv, "--dns", r.DNS)
		}
	}
	return argv
}

func sameRule(x, y RouteRule) bool {
	if x.Action != "proxy" {
		x.Exit, y.Exit = "", ""
	}
	if x.Action != "internal" {
		x.DNS, y.DNS = "", ""
	}
	return x == y
}

// SaveRouteRules turns the rules the page read (was) into want. `pvm route
// add` only appends, so the rules from the first difference on are
// removed, last first, and the rest of want added in order. A list that
// changed since the page read it is refused rather than overwritten.
func (a *App) SaveRouteRules(was, want []RouteRule) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	for _, r := range want {
		if err := a.checkRule(r); err != nil {
			return Task{}, err
		}
	}
	now, err := a.RouteRules()
	if err != nil {
		return Task{}, err
	}
	if !slices.EqualFunc(now, was, sameRule) {
		return Task{}, errors.New("the rules changed since this page read them; look at them again before saving")
	}
	first := 0
	for first < len(was) && first < len(want) && sameRule(was[first], want[first]) {
		first++
	}
	var steps []step
	for i := len(was) - 1; i >= first; i-- {
		steps = append(steps, one("route", "rm", strconv.Itoa(i))...)
	}
	for _, r := range want[first:] {
		steps = append(steps, one(ruleArgv(r)...)...)
	}
	if len(steps) == 0 {
		return Task{}, errors.New("the rules are unchanged")
	}
	return a.runTask("Save the routing rules", steps), nil
}

// ExplainRoute prints which rule or route a VM's traffic to target takes.
func (a *App) ExplainRoute(name, target string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if target == "" || strings.ContainsAny(target, " \t\n/") || strings.HasPrefix(target, "-") {
		return Task{}, fmt.Errorf("%q is not a domain or an address", target)
	}
	return a.runTask("Where "+name+" sends "+target, one("route", "explain", name, target)), nil
}

// ExitOptions are the settings `pvm exit set` changes. An empty field is
// left as it is.
type ExitOptions struct {
	TZ     string `json:"tz"`
	Locale string `json:"locale"`
	// IPMode is static, dynamic or off: whether pvm cuts the exit when its
	// address moves away from where it was first seen.
	IPMode  string `json:"ip_mode"`
	IPScope string `json:"ip_scope"` // city, region, country or any
	// Rebind takes the address the exit has now as the new anchor.
	Rebind bool `json:"rebind"`
}

func (a *App) SetExitOptions(name string, o ExitOptions) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := a.checkVia(name, false); err != nil || name == exit.RouteDirect || name == exit.RouteNoExit {
		return Task{}, fmt.Errorf("exit %q is not registered", name)
	}
	argv := []string{"exit", "set", name}
	for _, f := range []struct{ flag, value string }{{"tz", o.TZ}, {"locale", o.Locale}, {"ip-mode", o.IPMode}, {"ip-scope", o.IPScope}} {
		if strings.ContainsAny(f.value, " \t\n") || strings.HasPrefix(f.value, "-") {
			return Task{}, fmt.Errorf("%q is not a value for --%s", f.value, f.flag)
		}
		if f.value != "" {
			argv = append(argv, "--"+f.flag, f.value)
		}
	}
	if o.Rebind {
		argv = append(argv, "--rebind")
	}
	if len(argv) == 3 {
		return Task{}, errors.New("nothing to change")
	}
	return a.runTask("Change exit "+name, one(argv...)), nil
}

// ExportClientConfig writes a standard WireGuard config for another
// device to path, from PickSaveFile; the CLI never overwrites a file.
func (a *App) ExportClientConfig(name, path string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if !filepath.IsAbs(path) {
		return Task{}, fmt.Errorf("%q is not a full path", path)
	}
	return a.runTask("Export a WireGuard config of "+name, one("exit", "client-config", name, "--output", path)), nil
}

// PickMihomoFile shows a file dialog for a Clash, Mihomo or Surge config
// and returns "" when cancelled.
func (a *App) PickMihomoFile() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	if a.pickFile == nil {
		return "", errors.New("this window cannot open files")
	}
	return a.pickFile("Choose a Clash, Mihomo or Surge config", "*.yaml;*.yml;*.txt;*.conf")
}

// ImportMihomoExit adds an exit from the file at path, from
// PickMihomoFile. node picks the exit node, "" the first.
func (a *App) ImportMihomoExit(name, path, node string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if exit.Reserved(name) {
		return Task{}, fmt.Errorf("exit name %q is reserved for routes; choose another name", name)
	}
	if !filepath.IsAbs(path) {
		return Task{}, fmt.Errorf("%q is not a full path", path)
	}
	if strings.HasPrefix(node, "-") || strings.ContainsAny(node, "\n") {
		return Task{}, fmt.Errorf("%q is not a node name", node)
	}
	argv := []string{"exit", "import", name, "--file", path}
	if node != "" {
		argv = append(argv, "--select", node)
	}
	return a.runTask("Import exit "+name+" from "+filepath.Base(path), one(argv...)), nil
}
