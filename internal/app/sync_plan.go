package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Sync exchanges address books between two devices. The joining device plans
// the merge and the user resolves conflicts there; each device then applies
// only its own operations, and only if its address book is unchanged since it
// sent its snapshot.

const maxSyncOps = 3 * maxBundleEntries

var weakAliasName = regexp.MustCompile(`^unnamed-(tc|nodekey|ssh-public-key)(-[0-9]+)?$`)

var errSyncChanged = errors.New("the address book changed during sync; start a new sync")

// SyncEntry is an alias, or a public value derived from a device's own key.
type SyncEntry struct {
	Name   string   `json:"name,omitempty"`
	Type   string   `json:"type"`
	Value  string   `json:"value"`
	UsedBy []string `json:"used_by,omitempty"`
	// Locked marks a value that allow lists or SSH key references pin.
	Locked bool `json:"locked,omitempty"`
}

type SyncSnapshot struct {
	Device  string      `json:"device"`
	Aliases []SyncEntry `json:"aliases"`
	// Owned offers this device's client nodekeys and server addresses under
	// DEVICE-KEY names, which the peer adopts unless it already names them.
	Owned []SyncEntry `json:"owned"`
	// Keys lists every public value of this device's keys; the peer never
	// adds them to this device's address book.
	Keys []SyncEntry `json:"keys"`
}

type SyncOp struct {
	Op    string `json:"op"`
	Name  string `json:"name"`
	To    string `json:"to,omitempty"`
	Type  string `json:"type,omitempty"`
	Value string `json:"value,omitempty"`
}

type SyncOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type SyncConflict struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Details []string     `json:"details"`
	Options []SyncOption `json:"options"`
}

type SyncPlan struct {
	LocalDevice  string         `json:"local_device"`
	PeerDevice   string         `json:"peer_device"`
	Local        []SyncOp       `json:"-"`
	Peer         []SyncOp       `json:"-"`
	LocalChanges []string       `json:"local_changes"`
	PeerChanges  []string       `json:"peer_changes"`
	Conflicts    []SyncConflict `json:"conflicts"`
	Notes        []string       `json:"notes"`
	Unresolved   int            `json:"unresolved"`
}

func syncEntryKey(e SyncEntry) string { return bundleValueKey(e.Type, e.Value) }

func normalizedSyncEntry(kind, value string) (SyncEntry, bool) {
	switch kind {
	case aliasNodekey:
		value = normalizePeerKey(value)
	case aliasSSHKey:
		key, err := normalizeSSHPublicKey(value)
		if err != nil {
			return SyncEntry{}, false
		}
		value = key
	}
	e := SyncEntry{Type: kind, Value: value}
	return e, validateAlias(Remote{Type: kind, Value: value}) == nil
}

// syncAliases lists the address book as exchanged. Legacy placeholders that
// are not valid typed aliases cannot be transferred and are left out.
func syncAliases(c Config) []SyncEntry {
	out := []SyncEntry{}
	for _, name := range names(c.Remotes) {
		r := c.Remotes[name]
		e, ok := normalizedSyncEntry(aliasType(r), aliasValue(c, r))
		if !ok {
			continue
		}
		e.Name = name
		for _, id := range names(c.Services) {
			v := c.Services[id]
			pinned := containsString(v.Allow, name) || containsString(v.SSHKeyRefs, "alias:"+name)
			if v.Remote == name || pinned {
				e.UsedBy = append(e.UsedBy, id)
			}
			e.Locked = e.Locked || pinned
		}
		out = append(out, e)
	}
	return out
}

// RunningServeAddresses maps server key names to the live addresses of their
// running serve services, keyed by service name in addresses.
func RunningServeAddresses(c Config, addresses map[string]string) map[string]string {
	out := map[string]string{}
	for _, id := range names(c.Services) {
		v := c.Services[id]
		if v.Kind == "serve" && v.Enabled && addresses[id] != "" {
			out[serverIdentity(c, v)] = addresses[id]
		}
	}
	return out
}

func syncSnapshot(c Config, live map[string]string) (SyncSnapshot, error) {
	if c.DeviceName == "" {
		return SyncSnapshot{}, errors.New("set a device name before syncing")
	}
	snap := SyncSnapshot{Device: c.DeviceName, Aliases: syncAliases(c), Owned: []SyncEntry{}, Keys: []SyncEntry{}}
	used := map[string]bool{}
	for _, a := range snap.Aliases {
		used[a.Name] = true
	}
	keys := map[string]bool{}
	addKey := func(e SyncEntry) {
		if !keys[syncEntryKey(e)] {
			keys[syncEntryKey(e)] = true
			snap.Keys = append(snap.Keys, e)
		}
	}
	for _, name := range names(c.Keys) {
		k := c.Keys[name]
		if k.Role == sshKeyRole {
			continue
		}
		var offer SyncEntry
		if e, ok := normalizedSyncEntry(aliasNodekey, k.Public); ok {
			addKey(e)
			if k.Role == "client" {
				offer = e
			}
		}
		if k.Role == "server" {
			// Prefer the running address: an auto-region template may name a
			// different relay region than the one the server selected.
			for _, address := range []string{live[name], savedKeyAddress(k).Address} {
				if e, ok := normalizedSyncEntry(aliasTC, address); ok {
					addKey(e)
					if offer.Value == "" {
						offer = e
					}
				}
			}
		}
		if offer.Value != "" {
			offer.Name = deviceKeyAliasName(c.DeviceName, name, used)
			snap.Owned = append(snap.Owned, offer)
		}
	}
	return snap, nil
}

// deviceKeyAliasName names a key's public value for other devices, such as
// "macbook-tailcat-default" for the native key "tailcat:default".
func deviceKeyAliasName(device, key string, used map[string]bool) string {
	var b strings.Builder
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			b.WriteRune(r)
		} else if !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	base := device + "-" + strings.Trim(b.String(), "-_")
	base = strings.TrimRight(base[:min(len(base), 64)], "-_")
	name := base
	for n := 2; used[name]; n++ {
		suffix := fmt.Sprintf("-%d", n)
		name = strings.TrimRight(base[:min(len(base), 64-len(suffix))], "-_") + suffix
	}
	used[name] = true
	return name
}

func validateSyncSnapshot(s SyncSnapshot) error {
	if !validDeviceName.MatchString(s.Device) {
		return errors.New("peer sent an invalid device name")
	}
	if s.Aliases == nil || s.Owned == nil || s.Keys == nil {
		return errors.New("peer sent an incomplete snapshot")
	}
	if len(s.Aliases) > maxBundleEntries || len(s.Owned) > maxBundleEntries || len(s.Keys) > 2*maxBundleEntries {
		return errors.New("peer sent too many entries")
	}
	keys := map[string]bool{}
	for _, e := range s.Keys {
		if e.Type != aliasTC && e.Type != aliasNodekey {
			return errors.New("peer sent an invalid key value")
		}
		if n, ok := normalizedSyncEntry(e.Type, e.Value); !ok || n.Value != e.Value {
			return errors.New("peer sent an invalid key value")
		}
		keys[syncEntryKey(e)] = true
	}
	seen := map[string]bool{}
	for i, list := range [][]SyncEntry{s.Aliases, s.Owned} {
		for _, e := range list {
			if !validName.MatchString(e.Name) || seen[e.Name] {
				return fmt.Errorf("peer sent an invalid or duplicate alias name %q", e.Name)
			}
			seen[e.Name] = true
			if n, ok := normalizedSyncEntry(e.Type, e.Value); !ok || n.Value != e.Value {
				return fmt.Errorf("peer sent an invalid value for %s", e.Name)
			}
			if len(e.UsedBy) > maxBundleEntries {
				return errors.New("peer sent too many service references")
			}
			if i == 1 && !keys[syncEntryKey(e)] {
				return fmt.Errorf("peer offered %s without owning its key", e.Name)
			}
		}
	}
	return nil
}

type syncBookEntry struct {
	SyncEntry
	owned bool
}

type syncSide struct {
	device string
	book   map[string]syncBookEntry
	keys   map[string]bool
	// values maps value keys to the names of real (not owned) aliases.
	values map[string][]string
	added  map[string]bool
	// incoming marks value keys that planned operations give a chosen name.
	incoming map[string]bool
	ops      []SyncOp
}

func newSyncSide(s SyncSnapshot) *syncSide {
	side := &syncSide{device: s.Device, book: map[string]syncBookEntry{}, keys: map[string]bool{}, values: map[string][]string{}, added: map[string]bool{}, incoming: map[string]bool{}}
	for _, e := range s.Aliases {
		side.book[e.Name] = syncBookEntry{SyncEntry: e}
		side.values[syncEntryKey(e)] = append(side.values[syncEntryKey(e)], e.Name)
	}
	for _, e := range s.Owned {
		if _, exists := side.book[e.Name]; !exists {
			side.book[e.Name] = syncBookEntry{SyncEntry: e, owned: true}
		}
	}
	for _, e := range s.Keys {
		side.keys[syncEntryKey(e)] = true
	}
	return side
}

func (s *syncSide) add(name string, e SyncEntry) {
	s.added[name] = true
	s.expect(name, e)
	s.ops = append(s.ops, SyncOp{Op: "add", Name: name, Type: e.Type, Value: e.Value})
}
func (s *syncSide) rename(from, to string) {
	s.ops = append(s.ops, SyncOp{Op: "rename", Name: from, To: to})
}
func (s *syncSide) expect(name string, e SyncEntry) {
	if !weakAliasName.MatchString(name) {
		s.incoming[syncEntryKey(e)] = true
	}
}
func (s *syncSide) set(name string, e SyncEntry) {
	s.expect(name, e)
	s.ops = append(s.ops, SyncOp{Op: "set", Name: name, Type: e.Type, Value: e.Value})
}

// knowsStrong reports whether the side has a deliberately named alias for key.
func (s *syncSide) knowsStrong(key string) bool {
	return slices.ContainsFunc(s.values[key], func(n string) bool { return !weakAliasName.MatchString(n) })
}

type syncPlanner struct {
	local, peer *syncSide
	choices     map[string]string
	plan        SyncPlan
	reserved    map[string]bool
}

// PlanSync merges two address books. Conflicts without a valid choice add no
// operations and count as unresolved.
func PlanSync(local, peer SyncSnapshot, choices map[string]string) SyncPlan {
	p := &syncPlanner{local: newSyncSide(local), peer: newSyncSide(peer), choices: choices, reserved: map[string]bool{}}
	p.plan = SyncPlan{LocalDevice: local.Device, PeerDevice: peer.Device, LocalChanges: []string{}, PeerChanges: []string{}, Conflicts: []SyncConflict{}, Notes: []string{}}
	all := map[string]bool{}
	for _, side := range []*syncSide{p.local, p.peer} {
		for name := range side.book {
			all[name] = true
			p.reserved[name] = true
		}
	}
	type group struct{ local, peer []syncBookEntry }
	groups := map[string]*group{}
	for _, name := range names(all) {
		l, inLocal := p.local.book[name]
		r, inPeer := p.peer.book[name]
		switch {
		case inLocal && inPeer:
			lk, rk := syncEntryKey(l.SyncEntry), syncEntryKey(r.SyncEntry)
			switch {
			case lk == rk:
			case weakAliasName.MatchString(name) && !l.owned && !r.owned:
				// Placeholders that happen to share a name are unrelated
				// entries; match each by value instead.
				for _, g := range []struct {
					key string
					e   syncBookEntry
					l   bool
				}{{lk, l, true}, {rk, r, false}} {
					if groups[g.key] == nil {
						groups[g.key] = &group{}
					}
					if g.l {
						groups[g.key].local = append(groups[g.key].local, g.e)
					} else {
						groups[g.key].peer = append(groups[g.key].peer, g.e)
					}
				}
			default:
				p.sameName(name, l, r)
			}
		case inLocal:
			key := syncEntryKey(l.SyncEntry)
			if groups[key] == nil {
				groups[key] = &group{}
			}
			groups[key].local = append(groups[key].local, l)
		default:
			key := syncEntryKey(r.SyncEntry)
			if groups[key] == nil {
				groups[key] = &group{}
			}
			groups[key].peer = append(groups[key].peer, r)
		}
	}
	for _, key := range names(groups) {
		p.sameValue(key, groups[key].local, groups[key].peer)
	}
	p.plan.Local = orderSyncOps(p.local.ops)
	p.plan.Peer = orderSyncOps(p.peer.ops)
	for _, op := range p.plan.Local {
		p.plan.LocalChanges = append(p.plan.LocalChanges, DescribeSyncOp(op))
	}
	for _, op := range p.plan.Peer {
		p.plan.PeerChanges = append(p.plan.PeerChanges, DescribeSyncOp(op))
	}
	return p.plan
}

// Renames run first so "keep both" can move an alias aside before the
// incoming value takes its name.
func orderSyncOps(ops []SyncOp) []SyncOp {
	out := []SyncOp{}
	for _, kind := range []string{"rename", "set", "add"} {
		for _, op := range ops {
			if op.Op == kind {
				out = append(out, op)
			}
		}
	}
	return out
}

func (p *syncPlanner) choose(c SyncConflict) string {
	p.plan.Conflicts = append(p.plan.Conflicts, c)
	choice := p.choices[c.ID]
	for _, o := range c.Options {
		if o.ID == choice {
			return choice
		}
	}
	p.plan.Unresolved++
	return ""
}

// canSet reports whether a value change keeps the services that use e valid.
func canSet(e, next SyncEntry) bool {
	if syncEntryKey(e) == syncEntryKey(next) {
		return true
	}
	return !e.Locked && (len(e.UsedBy) == 0 || e.Type == next.Type)
}

func (p *syncPlanner) fresh(base string) string {
	base = strings.TrimRight(base[:min(len(base), 64)], "-_")
	name := base
	for n := 2; p.reserved[name]; n++ {
		suffix := fmt.Sprintf("-%d", n)
		name = strings.TrimRight(base[:min(len(base), 64-len(suffix))], "-_") + suffix
	}
	p.reserved[name] = true
	return name
}

func usedNote(e SyncEntry) string {
	if len(e.UsedBy) == 0 {
		return ""
	}
	return " (used by " + strings.Join(e.UsedBy, ", ") + ")"
}

func (p *syncPlanner) sameName(name string, l, r syncBookEntry) {
	switch {
	case l.owned && r.owned:
		p.plan.Notes = append(p.plan.Notes, fmt.Sprintf("Both devices offer different keys as %s; neither was changed.", name))
	case r.owned:
		p.ownerUpdate(p.local, p.peer, name, l.SyncEntry, r.SyncEntry)
	case l.owned:
		p.ownerUpdate(p.peer, p.local, name, r.SyncEntry, l.SyncEntry)
	default:
		p.nameConflict(name, l.SyncEntry, r.SyncEntry)
	}
}

// ownerUpdate handles an alias named like a key the other device owns: the
// owner's server address replaces a stale one automatically, while a changed
// nodekey grants different access and needs a decision.
func (p *syncPlanner) ownerUpdate(target, owner *syncSide, name string, existing, offered SyncEntry) {
	if !canSet(existing, offered) {
		p.plan.Notes = append(p.plan.Notes, fmt.Sprintf("Kept %s on %s%s; %s offers a different value.", name, target.device, usedNote(existing), owner.device))
		return
	}
	if existing.Type == aliasTC && offered.Type == aliasTC {
		target.set(name, offered)
		return
	}
	c := SyncConflict{
		ID:    "name:" + name,
		Title: fmt.Sprintf("%s changed its key %s", owner.device, name),
		Details: []string{
			fmt.Sprintf("%s: %s %s%s", target.device, existing.Type, shortSyncValue(existing.Value), usedNote(existing)),
			fmt.Sprintf("%s: %s %s", owner.device, offered.Type, shortSyncValue(offered.Value)),
		},
		Options: []SyncOption{
			{ID: "update", Label: fmt.Sprintf("Use %s's current key", owner.device)},
			{ID: "keep", Label: fmt.Sprintf("Keep the value on %s", target.device)},
		},
	}
	if p.choose(c) == "update" {
		target.set(name, offered)
	}
}

func (p *syncPlanner) nameConflict(name string, l, r SyncEntry) {
	c := SyncConflict{
		ID:    "name:" + name,
		Title: fmt.Sprintf("%s has different values", name),
		Details: []string{
			fmt.Sprintf("%s: %s %s%s", p.local.device, l.Type, shortSyncValue(l.Value), usedNote(l)),
			fmt.Sprintf("%s: %s %s%s", p.peer.device, r.Type, shortSyncValue(r.Value), usedNote(r)),
		},
	}
	if canSet(r, l) {
		c.Options = append(c.Options, SyncOption{ID: "local", Label: fmt.Sprintf("Use %s's value on both", p.local.device)})
	}
	if canSet(l, r) {
		c.Options = append(c.Options, SyncOption{ID: "peer", Label: fmt.Sprintf("Use %s's value on both", p.peer.device)})
	}
	// Reserve the name up front so the label matches the operation.
	aside := p.fresh(name + "-" + p.local.device)
	c.Options = append(c.Options, SyncOption{ID: "both", Label: fmt.Sprintf("Keep both; rename %s's to %s", p.local.device, aside)})
	switch p.choose(c) {
	case "local":
		p.peer.set(name, l)
	case "peer":
		p.local.set(name, r)
	case "both":
		p.local.rename(name, aside)
		p.local.add(name, r)
		p.peer.add(aside, l)
	}
}

func splitOwned(entries []syncBookEntry) (owned, real []syncBookEntry) {
	for _, e := range entries {
		if e.owned {
			owned = append(owned, e)
		} else {
			real = append(real, e)
		}
	}
	return owned, real
}

func (p *syncPlanner) sameValue(key string, local, peer []syncBookEntry) {
	localOwns, peerOwns := p.local.keys[key], p.peer.keys[key]
	switch {
	case localOwns && peerOwns:
		// A key shared by both devices is local to each; neither stores it.
	case localOwns:
		hints, _ := splitOwned(local)
		p.adopt(p.peer, key, hints, peer)
	case peerOwns:
		hints, _ := splitOwned(peer)
		p.adopt(p.local, key, hints, local)
	default:
		p.realNames(key, local, peer)
	}
}

// adopt gives the target the owner's name for one of the owner's keys, unless
// the target already chose its own name for it.
func (p *syncPlanner) adopt(target *syncSide, key string, hints, existing []syncBookEntry) {
	if len(hints) == 0 || target.knowsStrong(key) || target.incoming[key] {
		return
	}
	hint := hints[0]
	if len(existing) > 0 {
		target.rename(existing[0].Name, hint.Name)
		return
	}
	if len(target.values[key]) == 0 {
		target.add(hint.Name, hint.SyncEntry)
	}
}

// strongFirst orders deliberate names before unnamed-* placeholders.
func strongFirst(entries []syncBookEntry) []syncBookEntry {
	out := slices.Clone(entries)
	slices.SortStableFunc(out, func(a, b syncBookEntry) int {
		aw, bw := weakAliasName.MatchString(a.Name), weakAliasName.MatchString(b.Name)
		switch {
		case aw == bw:
			return strings.Compare(a.Name, b.Name)
		case aw:
			return 1
		default:
			return -1
		}
	})
	return out
}

func allWeak(entries []syncBookEntry) bool {
	return !slices.ContainsFunc(entries, func(e syncBookEntry) bool { return !weakAliasName.MatchString(e.Name) })
}

// mirror copies names to a target; placeholders are only copied when the
// target has no other name for the value, under a free placeholder name.
func (p *syncPlanner) mirror(target *syncSide, key string, entries []syncBookEntry) {
	knows := len(target.values[key]) > 0
	for _, e := range entries {
		name := e.Name
		if weakAliasName.MatchString(name) {
			if knows {
				continue
			}
			if _, taken := target.book[name]; taken || target.added[name] {
				name = p.fresh("unnamed-" + e.Type)
			}
		}
		target.add(name, e.SyncEntry)
	}
}

func (p *syncPlanner) realNames(key string, local, peer []syncBookEntry) {
	local, peer = strongFirst(local), strongFirst(peer)
	switch {
	case len(peer) == 0:
		p.mirror(p.peer, key, local)
		return
	case len(local) == 0:
		p.mirror(p.local, key, peer)
		return
	}
	// Placeholders take the other device's name without asking; two
	// placeholders for one value are left as they are.
	if allWeak(local) && allWeak(peer) {
		return
	}
	choice := "local"
	if allWeak(local) {
		choice = "peer"
	} else if !allWeak(peer) {
		var details []string
		for _, side := range []struct {
			device  string
			entries []syncBookEntry
		}{{p.local.device, local}, {p.peer.device, peer}} {
			list := []string{}
			for _, e := range side.entries {
				list = append(list, e.Name+usedNote(e.SyncEntry))
			}
			details = append(details, side.device+": "+strings.Join(list, ", "))
		}
		e := local[0].SyncEntry
		details = append(details, fmt.Sprintf("value: %s %s", e.Type, shortSyncValue(e.Value)))
		sum := sha256.Sum256([]byte(key))
		choice = p.choose(SyncConflict{
			ID:      "value:" + hex.EncodeToString(sum[:8]),
			Title:   fmt.Sprintf("The same %s has different names", e.Type),
			Details: details,
			Options: []SyncOption{
				{ID: "local", Label: fmt.Sprintf("Use %s's name %s on both", p.local.device, local[0].Name)},
				{ID: "peer", Label: fmt.Sprintf("Use %s's name %s on both", p.peer.device, peer[0].Name)},
				{ID: "both", Label: "Keep every name on both"},
			},
		})
	}
	switch choice {
	case "local":
		p.peer.rename(peer[0].Name, local[0].Name)
		p.peer.values[key] = append(p.peer.values[key], local[0].Name)
		p.local.values[key] = append(p.local.values[key], local[0].Name)
		p.mirror(p.peer, key, local[1:])
		p.mirror(p.local, key, peer[1:])
	case "peer":
		p.local.rename(local[0].Name, peer[0].Name)
		p.local.values[key] = append(p.local.values[key], peer[0].Name)
		p.peer.values[key] = append(p.peer.values[key], peer[0].Name)
		p.mirror(p.local, key, peer[1:])
		p.mirror(p.peer, key, local[1:])
	case "both":
		p.peer.values[key] = append(p.peer.values[key], peer[0].Name)
		p.local.values[key] = append(p.local.values[key], local[0].Name)
		p.mirror(p.peer, key, local)
		p.mirror(p.local, key, peer)
	}
}

func shortSyncValue(v string) string {
	if len(v) <= 28 {
		return v
	}
	return v[:14] + "…" + v[len(v)-10:]
}

func DescribeSyncOp(op SyncOp) string {
	switch op.Op {
	case "add":
		return fmt.Sprintf("add %s (%s %s)", op.Name, op.Type, shortSyncValue(op.Value))
	case "rename":
		return fmt.Sprintf("rename %s to %s", op.Name, op.To)
	case "set":
		return fmt.Sprintf("update %s to %s %s", op.Name, op.Type, shortSyncValue(op.Value))
	}
	return "unknown change " + op.Op
}

// applySyncOps applies operations with the same checks as alias set: renames
// carry service references, and pinned values cannot change.
func applySyncOps(c *Config, ops []SyncOp) error {
	if len(ops) > maxSyncOps {
		return errors.New("too many sync changes")
	}
	for _, op := range ops {
		if op.Op != "add" && op.Op != "rename" && op.Op != "set" {
			return fmt.Errorf("unknown sync change %q", op.Op)
		}
	}
	for _, op := range orderSyncOps(ops) {
		switch op.Op {
		case "rename":
			if err := renameAlias(c, op.Name, op.To); err != nil {
				return err
			}
			continue
		}
		e, ok := normalizedSyncEntry(op.Type, op.Value)
		if !ok {
			return fmt.Errorf("invalid value for %s", op.Name)
		}
		next := Remote{Type: e.Type, Value: e.Value}
		_, exists := c.Remotes[op.Name]
		if op.Op == "add" {
			if !validName.MatchString(op.Name) {
				return fmt.Errorf("invalid alias name %q", op.Name)
			}
			if exists {
				return fmt.Errorf("alias exists: %s", op.Name)
			}
		} else {
			if !exists {
				return fmt.Errorf("alias not found: %s", op.Name)
			}
			if err := checkPeerChange(*c, op.Name, next); err != nil {
				return err
			}
			if err := checkSSHAliasChange(*c, op.Name, next); err != nil {
				return err
			}
		}
		c.Remotes[op.Name] = next
	}
	return nil
}

// applySync applies ops only if the address book still matches what this
// device sent, so a plan never lands on aliases it did not see.
func (s Store) applySync(expected []SyncEntry, ops []SyncOp) error {
	want, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	return s.Update(func(c *Config) error {
		got, err := json.Marshal(syncAliases(*c))
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return errSyncChanged
		}
		return applySyncOps(c, ops)
	})
}

func syncSummary(ops []SyncOp) string {
	counts := map[string]int{}
	for _, op := range ops {
		counts[op.Op]++
	}
	if len(ops) == 0 {
		return "no changes"
	}
	return fmt.Sprintf("%d added, %d renamed, %d updated", counts["add"], counts["rename"], counts["set"])
}
