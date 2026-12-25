package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	autoRegion        = "auto"
	defaultDERPMapURL = "https://tailcat.dev/derpmap.json"
)

var validRelayHost = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]*[a-zA-Z0-9])?$`)

type relayRegion struct {
	RegionID   int
	RegionCode string
	RegionName string
}

// label starts with the region ID, so its first word is a valid region spec.
func (r relayRegion) label() string {
	return clean(strings.TrimSpace(fmt.Sprintf("%d %s %s", r.RegionID, r.RegionCode, r.RegionName)))
}

type relayNode struct{ HostName string }

// keyRegion is the relay choice stored in a server key: a region ID, -1 for
// selection at each startup, or custom relay hosts.
type keyRegion struct {
	id    int
	hosts []string
	label string
}

// fetchRegions reads the same DERP map that tailcat uses for servers.
func fetchRegions() ([]relayRegion, error) {
	url := os.Getenv("TAILCAT_DERPMAP_URL")
	if url == "" {
		url = defaultDERPMapURL
	}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, errors.New("invalid relay region list URL")
	}
	req.Header.Set("Tailcat-Mode", "server")
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not load relay regions: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("could not load relay regions: %s", res.Status)
	}
	var data struct{ Regions map[string]*relayRegion }
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&data); err != nil {
		return nil, errors.New("could not load relay regions: invalid response")
	}
	regions := []relayRegion{}
	for _, r := range data.Regions {
		if r != nil && r.RegionID > 0 {
			regions = append(regions, *r)
		}
	}
	if len(regions) == 0 {
		return nil, errors.New("could not load relay regions: the list is empty")
	}
	slices.SortFunc(regions, func(a, b relayRegion) int { return a.RegionID - b.RegionID })
	return regions, nil
}

// RegionLabels lists relay regions as "ID code name" for selection. The ID
// alone is accepted wherever a region is specified.
func RegionLabels() ([]string, error) {
	regions, err := fetchRegions()
	if err != nil {
		return nil, err
	}
	return regionLabels(regions), nil
}

func regionLabels(regions []relayRegion) []string {
	labels := make([]string, len(regions))
	for i, r := range regions {
		labels[i] = r.label()
	}
	return labels
}

// resolveRegion accepts auto, a region ID, code or name, or comma-separated
// relay hostnames. Only IDs, codes and names need the network.
func resolveRegion(spec string) (keyRegion, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return keyRegion{}, errors.New("--region must be auto, a region ID, code or name, or relay hostnames")
	}
	if strings.EqualFold(spec, autoRegion) {
		return keyRegion{id: -1, label: autoRegion}, nil
	}
	if strings.Contains(spec, ".") {
		hosts := split(spec)
		for i, host := range hosts {
			hosts[i] = strings.TrimSpace(host)
			if !validRelayHost.MatchString(hosts[i]) {
				return keyRegion{}, fmt.Errorf("invalid relay hostname %q", host)
			}
		}
		return keyRegion{hosts: hosts, label: strings.Join(hosts, ",")}, nil
	}
	regions, err := fetchRegions()
	if err != nil {
		return keyRegion{}, err
	}
	// Exact ID and code matches win over partial names.
	for _, r := range regions {
		if strconv.Itoa(r.RegionID) == spec || strings.EqualFold(r.RegionCode, spec) {
			return keyRegion{id: r.RegionID, label: r.label()}, nil
		}
	}
	matches := []relayRegion{}
	for _, r := range regions {
		if strings.Contains(strings.ToLower(r.RegionName), strings.ToLower(spec)) {
			matches = append(matches, r)
		}
	}
	switch len(matches) {
	case 1:
		return keyRegion{id: matches[0].RegionID, label: matches[0].label()}, nil
	case 0:
		return keyRegion{}, fmt.Errorf("no relay region matches %q; available: %s", spec, strings.Join(regionLabels(regions), ", "))
	}
	return keyRegion{}, fmt.Errorf("relay region %q is ambiguous: %s", spec, strings.Join(regionLabels(matches), ", "))
}

// savedRegion describes a server key's relay choice as a region spec.
func savedRegion(k Identity) string {
	var data struct {
		Public struct {
			RegionID int
			Region   []*struct{ Nodes []*relayNode }
		}
	}
	if k.Role != "server" || json.Unmarshal(k.Private, &data) != nil {
		return ""
	}
	hosts := []string{}
	for _, region := range data.Public.Region {
		if region == nil {
			continue
		}
		for _, node := range region.Nodes {
			if node != nil && node.HostName != "" {
				hosts = append(hosts, node.HostName)
			}
		}
	}
	switch {
	case len(hosts) > 0:
		return strings.Join(hosts, ",")
	case data.Public.RegionID == -1:
		return autoRegion
	case data.Public.RegionID > 0:
		return strconv.Itoa(data.Public.RegionID)
	}
	return ""
}

func (r keyRegion) spec() string {
	switch {
	case len(r.hosts) > 0:
		return strings.Join(r.hosts, ",")
	case r.id == -1:
		return autoRegion
	}
	return strconv.Itoa(r.id)
}

// apply replaces only the relay fields, keeping the key's identity, pre-shared
// key and any fields added by newer tailcat versions.
func (r keyRegion) apply(private json.RawMessage) (json.RawMessage, error) {
	var key, public map[string]json.RawMessage
	if json.Unmarshal(private, &key) != nil || json.Unmarshal(key["Public"], &public) != nil || public == nil {
		return nil, errors.New("invalid tailcat private key JSON")
	}
	delete(public, "Region")
	public["RegionID"] = json.RawMessage(strconv.Itoa(r.id))
	if len(r.hosts) > 0 {
		nodes := []relayNode{}
		for _, host := range r.hosts {
			nodes = append(nodes, relayNode{host})
		}
		region, err := json.Marshal([]any{map[string]any{"Nodes": nodes}})
		if err != nil {
			return nil, err
		}
		public["Region"] = region
	}
	var err error
	if key["Public"], err = json.Marshal(public); err != nil {
		return nil, err
	}
	return json.Marshal(key)
}

// ApplyRegion sets the relay region of a server private key.
func ApplyRegion(private json.RawMessage, spec string) (json.RawMessage, error) {
	region, err := resolveRegion(spec)
	if err != nil {
		return nil, err
	}
	return region.apply(private)
}

func (s Store) setKeyRegion(name, spec string, out io.Writer) error {
	find := func(c Config) (string, Identity, error) {
		id := resolveIdentity(c, name)
		k, ok := c.Keys[id]
		switch {
		case !ok:
			return id, k, errors.New("identity not found")
		case k.Role != "server":
			return id, k, errors.New("only server keys have a relay region")
		case k.Source == "tailcat":
			return id, k, errors.New("native tailcat keys are read-only here; their relay region cannot be changed")
		case len(k.Private) == 0:
			return id, k, errors.New("identity has no available private key")
		}
		return id, k, nil
	}
	c, err := s.Load()
	if err != nil {
		return err
	}
	if _, _, err = find(c); err != nil {
		return err
	}
	// Resolve before taking the configuration lock: it may use the network.
	region, err := resolveRegion(spec)
	if err != nil {
		return err
	}
	changed := false
	err = s.Update(func(c *Config) error {
		id, k, err := find(*c)
		if err != nil {
			return err
		}
		// Rewriting the same relay could drop its saved ports or certificate name.
		if savedRegion(k) == region.spec() {
			return nil
		}
		if k.Private, err = region.apply(k.Private); err != nil {
			return err
		}
		c.Keys[id] = k
		changed = true
		return nil
	})
	if err != nil {
		return err
	}
	if !changed {
		_, err = fmt.Fprintf(out, "%s already uses relay region %s.\n", name, region.label)
		return err
	}
	_, err = fmt.Fprintf(out, "Relay region of %s set to %s.\nIts TC address changed. Update the tc aliases that point to this server, or sync your devices.\nThe daemon restarts an enabled service that uses this key.\n", name, region.label)
	return err
}
