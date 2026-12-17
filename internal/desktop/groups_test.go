package desktop

import (
	"reflect"
	"testing"

	"github.com/huangzheng2016/pvm/internal/exit"
)

func TestDesktopExitAndRuleGroups(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"exit1", "exit2"} {
		if err := exit.SaveEntry(f.app.exitsDir(), &exit.Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := exit.SaveGroup(f.app.p.ExitGroupsFile(), f.app.exitsDir(), exit.Group{Name: "us-pool", Members: []string{"exit1", "exit2"}}); err != nil {
		t.Fatal(err)
	}
	f.daemon.set("/v1/exit-groups", `{"groups":[{"name":"us-pool","members":["exit1","exit2"],"active":"exit1"}]}`)
	f.daemon.set("/v1/clusters", `[{"id":1,"vm_exits":{"dev1":"work-rules"},"default_exit":"us-pool","rule_groups":{"work-rules":[{"type":"domain-suffix","pattern":"example.com","action":"direct"},{"type":"any","pattern":"*","action":"proxy","exit":"us-pool"}]}}]`)

	egs, err := f.app.ExitGroups()
	if err != nil || len(egs) != 1 || egs[0].Name != "us-pool" || egs[0].Active != "exit1" || !egs[0].Default {
		t.Fatalf("ExitGroups = %+v, %v", egs, err)
	}
	rgs, err := f.app.RouteGroups()
	if err != nil || len(rgs) != 1 || rgs[0].Name != "work-rules" || len(rgs[0].Rules) != 2 {
		t.Fatalf("RouteGroups = %+v, %v", rgs, err)
	}

	// Single drag-and-drop move emits one atomic `pvm route group move`.
	was := rgs[0].Rules
	swapped := []RouteRule{was[1], was[0]}
	tk, err := f.app.SaveRouteGroup("work-rules", was, swapped)
	if err != nil || !tk.OK {
		t.Fatalf("SaveRouteGroup move = %+v, %v", tk, err)
	}
	if got := f.runner.argvs(); !reflect.DeepEqual(got[len(got)-1], "route group move work-rules 0 1") {
		t.Fatalf("expected single atomic move, got %v", got)
	}

	// Nested rule group inside a rule must be rejected.
	if _, err := f.app.SaveRouteGroup("work-rules", was, []RouteRule{{Type: "any", Pattern: "*", Action: "proxy", Exit: "work-rules"}}); err == nil {
		t.Fatal("nested rule group should be refused")
	}

	// SetExitGroup runs `pvm exit group set`.
	if tk, err := f.app.SetExitGroup("us-pool", []string{"exit2", "exit1"}); err != nil || !tk.OK {
		t.Fatalf("SetExitGroup = %+v, %v", tk, err)
	}
}
