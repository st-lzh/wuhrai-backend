// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package hosts

import (
	"testing"
)

func TestParseSelector_Empty(t *testing.T) {
	s, err := ParseSelector("")
	if err != nil {
		t.Fatalf("expected no error for empty selector, got: %v", err)
	}
	if !s.IsEmpty() {
		t.Errorf("empty selector should report IsEmpty=true")
	}
	if !s.Matches(map[string]string{"any": "label"}) {
		t.Errorf("empty selector must match everything")
	}
}

func TestParseSelector_Equality(t *testing.T) {
	s := MustParseSelector("env=prod")
	if !s.Matches(map[string]string{"env": "prod"}) {
		t.Errorf("env=prod should match {env:prod}")
	}
	if s.Matches(map[string]string{"env": "dev"}) {
		t.Errorf("env=prod should not match {env:dev}")
	}
	if s.Matches(map[string]string{"role": "prod"}) {
		t.Errorf("env=prod should not match if key absent")
	}
}

func TestParseSelector_NotEqual(t *testing.T) {
	s := MustParseSelector("env!=prod")
	if s.Matches(map[string]string{"env": "prod"}) {
		t.Errorf("env!=prod should not match {env:prod}")
	}
	if !s.Matches(map[string]string{"env": "dev"}) {
		t.Errorf("env!=prod should match {env:dev}")
	}
	if !s.Matches(map[string]string{"other": "x"}) {
		t.Errorf("env!=prod should match when key absent (K8s semantics)")
	}
}

func TestParseSelector_InSet(t *testing.T) {
	s := MustParseSelector("tier in (web, api)")
	if !s.Matches(map[string]string{"tier": "web"}) {
		t.Errorf("'tier in (web,api)' should match web")
	}
	if !s.Matches(map[string]string{"tier": "api"}) {
		t.Errorf("'tier in (web,api)' should match api")
	}
	if s.Matches(map[string]string{"tier": "db"}) {
		t.Errorf("'tier in (web,api)' should not match db")
	}
}

func TestParseSelector_NotInSet(t *testing.T) {
	s := MustParseSelector("tier notin (db,cache)")
	if !s.Matches(map[string]string{"tier": "web"}) {
		t.Errorf("'tier notin (db,cache)' should match web")
	}
	if s.Matches(map[string]string{"tier": "db"}) {
		t.Errorf("'tier notin (db,cache)' should not match db")
	}
	if !s.Matches(map[string]string{"x": "y"}) {
		t.Errorf("'tier notin (db,cache)' should match when key absent")
	}
}

func TestParseSelector_Existence(t *testing.T) {
	s := MustParseSelector("canary")
	if !s.Matches(map[string]string{"canary": ""}) {
		t.Errorf("'canary' should match presence regardless of value")
	}
	if s.Matches(map[string]string{"env": "prod"}) {
		t.Errorf("'canary' should not match when key absent")
	}
	ns := MustParseSelector("!canary")
	if ns.Matches(map[string]string{"canary": "true"}) {
		t.Errorf("'!canary' should not match when key present")
	}
	if !ns.Matches(map[string]string{"env": "prod"}) {
		t.Errorf("'!canary' should match when key absent")
	}
}

func TestParseSelector_AND(t *testing.T) {
	s := MustParseSelector("env=prod,tier in (web,api),!canary")
	labels := map[string]string{"env": "prod", "tier": "web"}
	if !s.Matches(labels) {
		t.Errorf("compound selector should match labels=%v", labels)
	}
	labelsCanary := map[string]string{"env": "prod", "tier": "web", "canary": "true"}
	if s.Matches(labelsCanary) {
		t.Errorf("compound selector should reject canary host")
	}
	labelsDev := map[string]string{"env": "dev", "tier": "web"}
	if s.Matches(labelsDev) {
		t.Errorf("compound selector should reject dev")
	}
}

func TestParseSelector_Invalid(t *testing.T) {
	cases := []string{
		"env in prod",     // missing ()
		"env in ()",       // empty set
		"=value",          // missing key
		"!",               // missing key after !
		"env in (a,",      // unbalanced paren
	}
	for _, c := range cases {
		if _, err := ParseSelector(c); err == nil {
			t.Errorf("expected error for invalid selector %q", c)
		}
	}
}

func TestParseSelector_StringNormalize(t *testing.T) {
	s := MustParseSelector("env=prod, tier in (web,api)")
	got := s.String()
	if got != "env=prod,tier in (web,api)" {
		t.Errorf("normalized String() = %q", got)
	}
}

func TestInventory_Filter(t *testing.T) {
	inv := &Inventory{
		hosts: []HostEntry{
			{Name: "web-1", IP: "10.0.0.1", Labels: map[string]string{"env": "prod", "tier": "web"}},
			{Name: "web-2", IP: "10.0.0.2", Labels: map[string]string{"env": "prod", "tier": "web"}},
			{Name: "api-1", IP: "10.0.0.3", Labels: map[string]string{"env": "prod", "tier": "api"}},
			{Name: "db-1", IP: "10.0.0.4", Labels: map[string]string{"env": "prod", "tier": "db"}},
			{Name: "dev-1", IP: "10.0.0.5", Labels: map[string]string{"env": "dev", "tier": "web"}},
		},
	}

	got, err := inv.Filter("env=prod,tier!=db")
	if err != nil {
		t.Fatalf("Filter error: %v", err)
	}
	if len(got) != 3 {
		t.Errorf("expected 3 hosts matching env=prod,tier!=db; got %d", len(got))
	}
	for _, h := range got {
		if h.Labels["tier"] == "db" || h.Labels["env"] != "prod" {
			t.Errorf("unexpected host in filter: %+v", h)
		}
	}

	all, err := inv.Filter("")
	if err != nil {
		t.Fatalf("Filter empty: %v", err)
	}
	if len(all) != 5 {
		t.Errorf("empty selector should return all 5 hosts; got %d", len(all))
	}

	noMatch, err := inv.Filter("env=staging")
	if err != nil {
		t.Fatalf("Filter: %v", err)
	}
	if len(noMatch) != 0 {
		t.Errorf("no host should match env=staging; got %d", len(noMatch))
	}

	if _, err := inv.Filter("env in"); err == nil {
		t.Errorf("malformed selector should return error")
	}
}
