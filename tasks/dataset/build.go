package dataset

import (
	"context"
	"fmt"
	"sort"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
)

type Identity struct {
	Function string `json:"function_fingerprint"`
	Family   string `json:"family_id"`
}
type PoolStats struct {
	Seed          uint64 `json:"seed"`
	Split         string `json:"split"`
	Proposed      int    `json:"proposed"`
	SizeRejected  int    `json:"size_rejected"`
	DepthRejected int    `json:"depth_rejected"`
	Constant      int    `json:"constant_functions"`
	Trivial       int    `json:"at_most_one_operation_functions"`
	Eligible      int    `json:"eligible_before_grouping"`
	Selected      int    `json:"selected"`
}
type Record struct {
	Origin             Origin         `json:"origin"`
	Identity           Identity       `json:"identity"`
	GroupID            string         `json:"group_id"`
	StructuralHash     string         `json:"structural_hash"`
	ExpandedOperations int            `json:"expanded_operations"`
	Depth              int            `json:"depth"`
	Task               tasks.Spec     `json:"task"`
	Reference          ir.ProgramSpec `json:"reference"`
}
type Exclusion struct {
	DatasetID string `json:"dataset_id"`
	Digest    string `json:"bundle_digest"`
}

// Bundle is private generation/audit data. Search receives only exported task
// files. Seen includes discarded proposals, protecting all observed pilot data.
type Bundle struct {
	SchemaVersion string      `json:"schema_version"`
	SemanticsID   string      `json:"semantics_id"`
	FamilyVersion string      `json:"family_version"`
	Config        Config      `json:"config"`
	ConfigDigest  string      `json:"config_digest"`
	Exclusions    []Exclusion `json:"exclusions"`
	Seen          []Identity  `json:"seen_identities"`
	PoolStats     []PoolStats `json:"pool_stats"`
	Records       []Record    `json:"records"`
}

func (b *Bundle) Digest() string { return hashJSON(b) }

type candidate struct {
	program  *ir.Program
	task     *tasks.Task
	origin   Origin
	identity Identity
	eligible bool
	slot     int
}
type slot struct {
	profile Profile
	seed    uint64
}

// Generate validates any pilot archives before using their complete identity
// ledgers as exclusions. Main datasets require at least one pilot archive.
func Generate(ctx context.Context, c Config, pilots ...*Bundle) (*Bundle, error) {
	if ctx == nil {
		return nil, fmt.Errorf("nil context")
	}
	if len(pilots) > 0 {
		if _, err := Audit(ctx, pilots...); err != nil {
			return nil, fmt.Errorf("pilot audit: %w", err)
		}
	}
	return construct(ctx, c, pilots)
}
func construct(ctx context.Context, c Config, pilots []*Bundle) (*Bundle, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Phase == "main" && len(pilots) == 0 {
		return nil, fmt.Errorf("main generation requires audited pilot exclusions")
	}
	if c.Phase == "pilot" && len(pilots) > 0 {
		return nil, fmt.Errorf("pilot generation does not accept exclusions")
	}
	b := &Bundle{SchemaVersion: SchemaVersion, SemanticsID: ir.SemanticsID, FamilyVersion: FamilyVersion, Config: c, ConfigDigest: c.Digest(), Exclusions: []Exclusion{}, Seen: []Identity{}, PoolStats: []PoolStats{}, Records: []Record{}}
	excluded := []Identity{}
	ids := map[string]bool{c.DatasetID: true}
	for _, p := range pilots {
		if p == nil || p.Config.Phase != "pilot" || ids[p.Config.DatasetID] {
			return nil, fmt.Errorf("exclusions must be distinct pilot datasets")
		}
		ids[p.Config.DatasetID] = true
		b.Exclusions = append(b.Exclusions, Exclusion{p.Config.DatasetID, p.Digest()})
		excluded = append(excluded, p.Seen...)
	}
	sort.Slice(b.Exclusions, func(i, j int) bool { return b.Exclusions[i].DatasetID < b.Exclusions[j].DatasetID })
	trivial, err := trivialFunctions(ctx)
	if err != nil {
		return nil, err
	}
	pool := []candidate{}
	slots := []slot{}
	seen := map[Identity]bool{}
	for _, seed := range c.Seeds {
		for _, profile := range c.Profiles {
			index := len(slots)
			slots = append(slots, slot{profile, seed})
			stats := PoolStats{Seed: seed, Split: profile.Split}
			for attempt := 0; attempt < profile.Count*c.PoolMultiplier; attempt++ {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				p, origin, err := generateGraph(c, profile, seed, attempt)
				if err != nil {
					return nil, err
				}
				t, err := referenceTask(ctx, p, origin.Namespace)
				if err != nil {
					return nil, err
				}
				fp, _ := t.FunctionFingerprint()
				family, err := FamilyID(p)
				if err != nil {
					return nil, err
				}
				identity := Identity{fp, family}
				seen[identity] = true
				stats.Proposed++
				values, _ := t.Outputs()
				constant := true
				for _, v := range values {
					if v != values[0] {
						constant = false
						break
					}
				}
				if constant {
					stats.Constant++
				}
				if trivial[fp] {
					stats.Trivial++
				}
				eligible := true
				// Exact target size prevents normalisation from silently changing the
				// declared size distribution; algebraic complexity remains unknown.
				if p.ExpandedSize() != origin.TargetOperations {
					stats.SizeRejected++
					eligible = false
				}
				if depth(p) > profile.MaxDepth {
					stats.DepthRejected++
					eligible = false
				}
				if c.RejectTrivial && trivial[fp] {
					eligible = false
				}
				if eligible {
					stats.Eligible++
				}
				pool = append(pool, candidate{p, t, origin, identity, eligible, index})
			}
			b.PoolStats = append(b.PoolStats, stats)
		}
	}
	for identity := range seen {
		b.Seen = append(b.Seen, identity)
	}
	sortIdentities(b.Seen)
	identities := make([]Identity, len(pool))
	for i, p := range pool {
		identities[i] = p.identity
	}
	groups := groupIdentities(identities, excluded)
	// All candidates (including rejected bridges) are grouped before any split
	// assignment. A group supplies at most one task in the entire dataset.
	used := map[string]bool{}
	for si, s := range slots {
		for _, g := range groups {
			if g.blocked || used[g.id] {
				continue
			}
			selected := -1
			for _, i := range g.members {
				if pool[i].slot == si && pool[i].eligible {
					selected = i
					break
				}
			}
			if selected < 0 {
				continue
			}
			p := pool[selected]
			spec, err := p.task.Spec()
			if err != nil {
				return nil, err
			}
			b.Records = append(b.Records, Record{p.origin, p.identity, g.id, p.program.StructuralHash(), p.program.ExpandedSize(), depth(p.program), spec, p.program.ExpandedSpec()})
			used[g.id] = true
			b.PoolStats[si].Selected++
			if b.PoolStats[si].Selected == s.profile.Count {
				break
			}
		}
		if b.PoolStats[si].Selected != s.profile.Count {
			return nil, fmt.Errorf("INSUFFICIENT_GROUPS: %s/%d: selected %d of %d; revise generator on pilot, never relax separation", s.profile.Split, s.seed, b.PoolStats[si].Selected, s.profile.Count)
		}
	}
	return b, nil
}
func sortIdentities(v []Identity) {
	sort.Slice(v, func(i, j int) bool {
		if v[i].Function != v[j].Function {
			return v[i].Function < v[j].Function
		}
		return v[i].Family < v[j].Family
	})
}

type group struct {
	id      string
	members []int
	blocked bool
}

// Connected components of the union of equality relations, not two separate
// deduplication passes: A~function B~family C must stay in one group.
func groupIdentities(pool, excluded []Identity) []group {
	all := append(append([]Identity(nil), pool...), excluded...)
	parent := make([]int, len(all))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	union := func(a, b int) {
		a, b = find(a), find(b)
		if a != b {
			if a > b {
				a, b = b, a
			}
			parent[b] = a
		}
	}
	keys := map[string]int{}
	for i, v := range all {
		for _, key := range []string{"function/" + v.Function, "family/" + v.Family} {
			if old, ok := keys[key]; ok {
				union(i, old)
			} else {
				keys[key] = i
			}
		}
	}
	components := map[int]*group{}
	tokens := map[int]map[string]bool{}
	for i, v := range all {
		root := find(i)
		g := components[root]
		if g == nil {
			g = &group{}
			components[root] = g
			tokens[root] = map[string]bool{}
		}
		if i < len(pool) {
			g.members = append(g.members, i)
		} else {
			g.blocked = true
		}
		tokens[root]["function/"+v.Function] = true
		tokens[root]["family/"+v.Family] = true
	}
	result := []group{}
	for root, g := range components {
		if len(g.members) == 0 {
			continue
		}
		parts := []string{"bv4-function-family-component-v1"}
		for key := range tokens[root] {
			parts = append(parts, key)
		}
		sort.Strings(parts)
		g.id = hashJSON(parts)
		result = append(result, *g)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].id < result[j].id })
	return result
}
