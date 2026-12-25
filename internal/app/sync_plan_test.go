package app

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func testNodekey(n int) string { return fmt.Sprintf("nodekey:%064x", n) }

func syncAlias(name, kind, value string) SyncEntry {
	return SyncEntry{Name: name, Type: kind, Value: value}
}

func syncSnap(device string, aliases ...SyncEntry) SyncSnapshot {
	return SyncSnapshot{Device: device, Aliases: aliases, Owned: []SyncEntry{}, Keys: []SyncEntry{}}
}

// own records a key value the device owns, offered under name when non-empty.
func own(s SyncSnapshot, name, kind, value string) SyncSnapshot {
	s.Keys = append(s.Keys, SyncEntry{Type: kind, Value: value})
	if name != "" {
		s.Owned = append(s.Owned, syncAlias(name, kind, value))
	}
	return s
}

func opsText(ops []SyncOp) []string {
	out := []string{}
	for _, op := range ops {
		switch op.Op {
		case "rename":
			out = append(out, "rename "+op.Name+" "+op.To)
		default:
			out = append(out, op.Op+" "+op.Name+" "+op.Value)
		}
	}
	return out
}

func expectOps(t *testing.T, label string, got []SyncOp, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if g := opsText(got); !reflect.DeepEqual(g, want) {
		t.Errorf("%s ops = %q, want %q", label, g, want)
	}
}

func TestPlanSyncMirrorsAndSkipsEqualAliases(t *testing.T) {
	local := syncSnap("s25", syncAlias("home", aliasTC, "tc-home"), syncAlias("phone-only", aliasTC, "tc-phone"))
	peer := syncSnap("mac", syncAlias("home", aliasTC, "tc-home"), syncAlias("laptop", aliasNodekey, testNodekey(1)))
	plan := PlanSync(local, peer, nil)
	expectOps(t, "local", plan.Local, "add laptop "+testNodekey(1))
	expectOps(t, "peer", plan.Peer, "add phone-only tc-phone")
	if len(plan.Conflicts) != 0 || plan.Unresolved != 0 {
		t.Fatal("unexpected conflicts", plan.Conflicts)
	}
	if !reflect.DeepEqual(plan, PlanSync(local, peer, nil)) {
		t.Fatal("planning is not deterministic")
	}
}

func TestPlanSyncNameConflictChoices(t *testing.T) {
	local := syncSnap("s25", syncAlias("home", aliasTC, "tc-new"))
	peer := syncSnap("mac", syncAlias("home", aliasTC, "tc-old"))
	plan := PlanSync(local, peer, nil)
	if plan.Unresolved != 1 || len(plan.Conflicts) != 1 || plan.Conflicts[0].ID != "name:home" {
		t.Fatalf("conflict not reported: %+v", plan)
	}
	expectOps(t, "unresolved local", plan.Local)
	expectOps(t, "unresolved peer", plan.Peer)
	for choice, want := range map[string][2][]string{
		"local": {nil, {"set home tc-new"}},
		"peer":  {{"set home tc-old"}, nil},
		"both":  {{"rename home home-s25", "add home tc-old"}, {"add home-s25 tc-new"}},
	} {
		plan := PlanSync(local, peer, map[string]string{"name:home": choice})
		if plan.Unresolved != 0 {
			t.Fatal(choice, "left unresolved")
		}
		expectOps(t, choice+" local", plan.Local, want[0]...)
		expectOps(t, choice+" peer", plan.Peer, want[1]...)
	}
	if plan := PlanSync(local, peer, map[string]string{"name:home": "bogus"}); plan.Unresolved != 1 {
		t.Fatal("invalid choice accepted")
	}
}

func TestPlanSyncProtectsPinnedValues(t *testing.T) {
	pinned := syncAlias("friend", aliasNodekey, testNodekey(1))
	pinned.UsedBy, pinned.Locked = []string{"web"}, true
	local := syncSnap("s25", pinned)
	peer := syncSnap("mac", syncAlias("friend", aliasNodekey, testNodekey(2)))
	ids := []string{}
	for _, o := range PlanSync(local, peer, nil).Conflicts[0].Options {
		ids = append(ids, o.ID)
	}
	if !reflect.DeepEqual(ids, []string{"local", "both"}) {
		t.Fatalf("pinned value could be replaced: %q", ids)
	}
	// A forward destination may change address but not become another type.
	forward := syncAlias("home", aliasTC, "tc-home")
	forward.UsedBy = []string{"proxy"}
	plan := PlanSync(syncSnap("s25", forward), syncSnap("mac", syncAlias("home", aliasNodekey, testNodekey(3))), nil)
	for _, o := range plan.Conflicts[0].Options {
		if o.ID == "peer" {
			t.Fatal("forward alias could change type")
		}
	}
}

func TestPlanSyncValueConflictChoices(t *testing.T) {
	local := syncSnap("s25", syncAlias("home", aliasTC, "tc-home"))
	peer := syncSnap("mac", syncAlias("house", aliasTC, "tc-home"), syncAlias("unnamed-tc", aliasTC, "tc-home"))
	plan := PlanSync(local, peer, nil)
	if plan.Unresolved != 1 || !strings.HasPrefix(plan.Conflicts[0].ID, "value:") {
		t.Fatalf("value conflict not reported: %+v", plan.Conflicts)
	}
	id := plan.Conflicts[0].ID
	for choice, want := range map[string][2][]string{
		// The placeholder is not copied to a device that already names the value.
		"local": {nil, {"rename house home"}},
		"peer":  {{"rename home house"}, nil},
		"both":  {{"add house tc-home"}, {"add home tc-home"}},
	} {
		plan := PlanSync(local, peer, map[string]string{id: choice})
		expectOps(t, choice+" local", plan.Local, want[0]...)
		expectOps(t, choice+" peer", plan.Peer, want[1]...)
	}
}

func TestPlanSyncReplacesPlaceholdersWithoutAsking(t *testing.T) {
	local := syncSnap("s25", syncAlias("unnamed-tc", aliasTC, "tc-home"), syncAlias("unnamed-tc-2", aliasTC, "tc-office"))
	peer := syncSnap("mac", syncAlias("home", aliasTC, "tc-home"), syncAlias("unnamed-tc", aliasTC, "tc-office"))
	plan := PlanSync(local, peer, nil)
	if plan.Unresolved != 0 {
		t.Fatal("placeholders produced conflicts", plan.Conflicts)
	}
	// Two placeholders for tc-office stay as they are; neither name is better.
	expectOps(t, "local", plan.Local, "rename unnamed-tc home")
	expectOps(t, "peer", plan.Peer)
}

func TestPlanSyncRenamesCollidingPlaceholders(t *testing.T) {
	local := syncSnap("s25", syncAlias("unnamed-tc", aliasTC, "tc-x"))
	peer := syncSnap("mac", syncAlias("unnamed-tc", aliasTC, "tc-y"))
	plan := PlanSync(local, peer, nil)
	if plan.Unresolved != 0 {
		t.Fatal("placeholder names conflicted", plan.Conflicts)
	}
	expectOps(t, "local", plan.Local, "add unnamed-tc-3 tc-y")
	expectOps(t, "peer", plan.Peer, "add unnamed-tc-2 tc-x")
}

func TestPlanSyncAdoptsOwnedKeyNames(t *testing.T) {
	local := own(syncSnap("s25"), "s25-phone", aliasNodekey, testNodekey(1))
	local = own(local, "", aliasNodekey, testNodekey(2)) // a server nodekey, not offered
	for _, tt := range []struct {
		name  string
		peer  SyncSnapshot
		local []string
		ops   []string
	}{
		{"unknown value is added", syncSnap("mac"), nil, []string{"add s25-phone " + testNodekey(1)}},
		{"placeholder is renamed", syncSnap("mac", syncAlias("unnamed-nodekey", aliasNodekey, testNodekey(1))), nil, []string{"rename unnamed-nodekey s25-phone"}},
		{"deliberate name is kept", syncSnap("mac", syncAlias("galaxy", aliasNodekey, testNodekey(1))), nil, nil},
		{"own key is never added back", syncSnap("mac", syncAlias("my-server", aliasNodekey, testNodekey(2))), nil, []string{"add s25-phone " + testNodekey(1)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			plan := PlanSync(local, tt.peer, nil)
			expectOps(t, "local", plan.Local, tt.local...)
			expectOps(t, "peer", plan.Peer, tt.ops...)
			if plan.Unresolved != 0 {
				t.Fatal("unexpected conflict", plan.Conflicts)
			}
		})
	}
	both := own(syncSnap("mac"), "mac-phone", aliasNodekey, testNodekey(1))
	if plan := PlanSync(local, both, nil); len(plan.Local)+len(plan.Peer) != 0 {
		t.Fatal("a shared key was copied", plan)
	}
}

func TestPlanSyncFollowsOwnersKeys(t *testing.T) {
	peer := own(syncSnap("mac"), "mac-server", aliasTC, "tc-new-region")
	local := syncSnap("s25", syncAlias("mac-server", aliasTC, "tc-old-region"))
	plan := PlanSync(local, peer, nil)
	expectOps(t, "server address", plan.Local, "set mac-server tc-new-region")
	if plan.Unresolved != 0 {
		t.Fatal("server address change needed a decision")
	}

	peer = own(syncSnap("mac"), "mac-laptop", aliasNodekey, testNodekey(9))
	stale := syncAlias("mac-laptop", aliasNodekey, testNodekey(8))
	plan = PlanSync(syncSnap("s25", stale), peer, nil)
	if plan.Unresolved != 1 || plan.Conflicts[0].ID != "name:mac-laptop" {
		t.Fatal("nodekey change applied without a decision", plan)
	}
	plan = PlanSync(syncSnap("s25", stale), peer, map[string]string{"name:mac-laptop": "update"})
	expectOps(t, "update", plan.Local, "set mac-laptop "+testNodekey(9))

	stale.UsedBy, stale.Locked = []string{"web"}, true
	plan = PlanSync(syncSnap("s25", stale), peer, nil)
	if plan.Unresolved != 0 || len(plan.Local) != 0 || len(plan.Notes) != 1 {
		t.Fatalf("pinned alias not kept with a note: %+v", plan)
	}
}

// A renamed-by-hand alias moved to a new server key must not gain a second
// alias for the same address under the key's DEVICE-KEY name.
func TestPlanSyncDoesNotDuplicateUpdatedAliasForOwnedKey(t *testing.T) {
	phone := syncSnap("fold", syncAlias("mini-tc", aliasTC, "tc-old"))
	mac := own(syncSnap("mini", syncAlias("mini-tc", aliasTC, "tc-new")), "mini-tokyo", aliasTC, "tc-new")
	for _, test := range []struct {
		choice      string
		phone, mini []string
	}{
		{"peer", []string{"set mini-tc tc-new"}, nil},
		{"local", []string{"add mini-tokyo tc-new"}, []string{"set mini-tc tc-old"}},
		{"both", []string{"rename mini-tc mini-tc-fold", "add mini-tc tc-new"}, []string{"add mini-tc-fold tc-old"}},
	} {
		plan := PlanSync(phone, mac, map[string]string{"name:mini-tc": test.choice})
		expectOps(t, test.choice+" phone", plan.Local, test.phone...)
		expectOps(t, test.choice+" mini", plan.Peer, test.mini...)
	}
	// The same merge planned by the other device.
	plan := PlanSync(mac, phone, map[string]string{"name:mini-tc": "local"})
	expectOps(t, "reversed phone", plan.Peer, "set mini-tc tc-new")
	expectOps(t, "reversed mini", plan.Local)
}

func syncTestConfig(device string) Config {
	c := empty()
	c.DeviceName = device
	return c
}

func TestSyncSnapshotOffersKeysUnderDeviceNames(t *testing.T) {
	c := syncTestConfig("mac")
	c.Keys["laptop"] = testIdentity("client", 1)
	c.Keys["host"] = testIdentity("server", 2)
	c.Keys["ssh-id"] = Identity{Role: sshKeyRole}
	c.Remotes["mac-laptop"] = Remote{Type: aliasTC, Value: "tc-taken"}
	c.Remotes["friend"] = Remote{Type: aliasNodekey, Value: testIdentity("client", 3).Public}
	c.Services["web"] = Service{Kind: "serve", ServerKey: "host", Ports: []string{"80"}, Allow: []string{"friend"}, Enabled: true}
	c.Services["proxy"] = Service{Kind: "forward", Remote: "mac-laptop", Ports: []string{"8080:80"}}
	snap, err := syncSnapshot(c, RunningServeAddresses(c, map[string]string{"web": "tc-live"}))
	if err != nil {
		t.Fatal(err)
	}
	want := []SyncEntry{
		syncAlias("mac-host", aliasTC, "tc-live"),
		syncAlias("mac-laptop-2", aliasNodekey, c.Keys["laptop"].Public),
	}
	if !reflect.DeepEqual(snap.Owned, want) {
		t.Fatalf("owned = %+v", snap.Owned)
	}
	if len(snap.Keys) != 3 {
		t.Fatalf("keys = %+v", snap.Keys)
	}
	friend := snap.Aliases[0]
	if friend.Name != "friend" || !friend.Locked || !reflect.DeepEqual(friend.UsedBy, []string{"web"}) {
		t.Fatalf("friend = %+v", friend)
	}
	if forward := snap.Aliases[1]; forward.Locked || !reflect.DeepEqual(forward.UsedBy, []string{"proxy"}) {
		t.Fatalf("forward alias = %+v", forward)
	}
	if err := validateSyncSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	if _, err := syncSnapshot(empty(), nil); err == nil {
		t.Fatal("snapshot without a device name")
	}
	used := map[string]bool{}
	if got := deviceKeyAliasName("mac", "tailcat:my key", used); got != "mac-tailcat-my-key" {
		t.Fatal("native key name", got)
	}
	if got := deviceKeyAliasName(strings.Repeat("d", 24), strings.Repeat("k", 64), used); len(got) != 64 || !validName.MatchString(got) {
		t.Fatal("long name", got)
	}
}

func TestValidateSyncSnapshotRejectsMalformedPeers(t *testing.T) {
	good := own(syncSnap("mac", syncAlias("home", aliasTC, "tc-home")), "mac-laptop", aliasNodekey, testNodekey(1))
	if err := validateSyncSnapshot(good); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*SyncSnapshot){
		"device":           func(s *SyncSnapshot) { s.Device = "bad name" },
		"null list":        func(s *SyncSnapshot) { s.Keys = nil },
		"duplicate name":   func(s *SyncSnapshot) { s.Owned[0].Name = "home" },
		"invalid value":    func(s *SyncSnapshot) { s.Aliases[0].Value = "home" },
		"unnormalized key": func(s *SyncSnapshot) { s.Aliases[0] = syncAlias("k", aliasNodekey, strings.ToUpper(testNodekey(10))) },
		"unowned offer":    func(s *SyncSnapshot) { s.Keys = []SyncEntry{} },
		"invalid key type": func(s *SyncSnapshot) { s.Keys[0].Type = aliasSSHKey },
	} {
		s := good
		s.Aliases = slices.Clone(good.Aliases)
		s.Owned = slices.Clone(good.Owned)
		s.Keys = slices.Clone(good.Keys)
		mutate(&s)
		if validateSyncSnapshot(s) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestApplySyncOpsKeepsServicesConsistent(t *testing.T) {
	c := fixture()
	c = normalizeAliases(c)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	err := applySyncOps(&c, []SyncOp{
		{Op: "add", Name: "home", Type: aliasTC, Value: "tc-incoming"},
		{Op: "rename", Name: "home", To: "home-s25"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Services["web"].Allow[0] != "friend" || c.Remotes["home"].Value != "tc-incoming" {
		t.Fatalf("rename before add not applied: %+v", c.Remotes)
	}
	before := c.Remotes["friend"]
	if err := applySyncOps(&c, []SyncOp{{Op: "set", Name: "friend", Type: aliasNodekey, Value: testNodekey(5)}}); err == nil {
		t.Fatal("changed a nodekey used by an allow list")
	}
	if c.Remotes["friend"] != before {
		t.Fatal("rejected change was applied")
	}
	if err := applySyncOps(&c, []SyncOp{{Op: "rename", Name: "friend", To: "buddy"}}); err != nil {
		t.Fatal(err)
	}
	if c.Services["web"].Allow[0] != "buddy" {
		t.Fatal("rename did not carry the allow list")
	}
	for _, op := range []SyncOp{
		{Op: "add", Name: "buddy", Type: aliasTC, Value: "tc-x"},
		{Op: "add", Name: "bad name", Type: aliasTC, Value: "tc-x"},
		{Op: "set", Name: "missing", Type: aliasTC, Value: "tc-x"},
		{Op: "delete", Name: "buddy"},
	} {
		if err := applySyncOps(&c, []SyncOp{op}); err == nil {
			t.Errorf("%+v accepted", op)
		}
	}
}

func TestApplySyncRejectsChangedAddressBook(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.SetDeviceName("mac"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Load()
	snap, _ := syncSnapshot(c, nil)
	if err := runWithStore(s, []string{"alias", "add", "late", "--type", "tc", "--value", "tc-late"}, strings.NewReader(""), &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if err := s.applySync(snap.Aliases, []SyncOp{{Op: "add", Name: "home", Type: aliasTC, Value: "tc-home"}}); err != errSyncChanged {
		t.Fatal("stale plan applied:", err)
	}
	c, _ = s.Load()
	snap, _ = syncSnapshot(c, nil)
	if err := s.applySync(snap.Aliases, []SyncOp{{Op: "add", Name: "home", Type: aliasTC, Value: "tc-home"}}); err != nil {
		t.Fatal(err)
	}
}

// Both devices must agree after applying a plan, and a second sync must have
// nothing left to do, whichever way each conflict is resolved.
func TestPlanSyncConverges(t *testing.T) {
	for _, choice := range []string{"local", "peer", "both"} {
		t.Run(choice, func(t *testing.T) { testPlanSyncConverges(t, choice) })
	}
}

func testPlanSyncConverges(t *testing.T, choice string) {
	mac := syncTestConfig("mac")
	mac.Keys["laptop"] = testIdentity("client", 1)
	mac.Remotes["home"] = Remote{Type: aliasTC, Value: "tc-home"}
	mac.Remotes["office"] = Remote{Type: aliasTC, Value: "tc-office-mac"}
	mac.Remotes["unnamed-nodekey"] = Remote{Type: aliasNodekey, Value: testIdentity("client", 2).Public}
	phone := syncTestConfig("s25")
	phone.Keys["phone"] = testIdentity("client", 2)
	phone.Remotes["house"] = Remote{Type: aliasTC, Value: "tc-home"}
	phone.Remotes["office"] = Remote{Type: aliasTC, Value: "tc-office-phone"}
	phone.Remotes["unnamed-nodekey"] = Remote{Type: aliasNodekey, Value: testIdentity("client", 1).Public}
	phone.Remotes["cafe"] = Remote{Type: aliasTC, Value: "tc-cafe"}

	local, _ := syncSnapshot(phone, nil)
	peer, _ := syncSnapshot(mac, nil)
	plan := PlanSync(local, peer, nil)
	choices := map[string]string{}
	for _, c := range plan.Conflicts {
		choices[c.ID] = choice
	}
	plan = PlanSync(local, peer, choices)
	if plan.Unresolved != 0 {
		t.Fatal("unresolved", plan.Conflicts)
	}
	if err := applySyncOps(&phone, plan.Local); err != nil {
		t.Fatal(err)
	}
	if err := applySyncOps(&mac, plan.Peer); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Config{phone, mac} {
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	local, _ = syncSnapshot(phone, nil)
	peer, _ = syncSnapshot(mac, nil)
	again := PlanSync(local, peer, nil)
	if len(again.Local)+len(again.Peer)+len(again.Conflicts) != 0 {
		t.Fatalf("second sync not empty: %+v", again)
	}
	if phone.Remotes["mac-laptop"].Value != mac.Keys["laptop"].Public || mac.Remotes["s25-phone"].Value != phone.Keys["phone"].Public {
		t.Fatalf("placeholders not replaced by device names: phone %v mac %v", names(phone.Remotes), names(mac.Remotes))
	}
	if choice == "both" && (phone.Remotes["office-s25"].Value != "tc-office-phone" || mac.Remotes["office"].Value != "tc-office-mac") {
		t.Fatal("keep both did not preserve each value")
	}
	// Each device stores the other's keys as aliases but not its own.
	book := func(c, other Config) []string {
		out := []string{}
		for _, n := range names(c.Remotes) {
			if _, ok := other.Keys[strings.TrimPrefix(n, other.DeviceName+"-")]; !ok {
				out = append(out, n+"="+c.Remotes[n].Value)
			}
		}
		return out
	}
	if a, b := book(phone, mac), book(mac, phone); !reflect.DeepEqual(a, b) {
		t.Fatalf("address books differ: %v / %v", a, b)
	}
}
