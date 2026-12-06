package model

import (
	"sort"
	"strings"
)

// Link is one resolved end of a relation, seen from a given resource.
type Link struct {
	Kind RelationKind
	Via  string
	// Ref is the reference as configured: an ARN, id, URL or DNS name.
	Ref string
	// Resource is the scanned resource Ref resolved to, or nil when it
	// points at something cloudlume did not scan (another account, a
	// region not selected, a service not covered, or the public internet).
	Resource *Resource
}

// Graph indexes a set of resources by every identifier other resources use
// to point at them, and turns each resource's Relations into links in
// both directions: what a resource depends on and what depends on it.
type Graph struct {
	byKey  map[string]*Resource
	lookup map[string]string // normalized ARN/alias → resource key
	out    map[string][]Link // resource key → links it points at
	in     map[string][]Link // resource key → links pointing at it
}

// BuildGraph indexes rs. The slice must not be modified while the graph
// is in use: links point into it.
func BuildGraph(rs []Resource) *Graph {
	g := &Graph{
		byKey:  make(map[string]*Resource, len(rs)),
		lookup: make(map[string]string, len(rs)*2),
		out:    map[string][]Link{},
		in:     map[string][]Link{},
	}
	for i := range rs {
		r := &rs[i]
		key := r.Key()
		g.byKey[key] = r
		g.index(r.ARN, key)
		for _, a := range r.Aliases {
			g.index(a, key)
		}
	}

	type edgeID struct{ from, to, kind string }
	seen := map[edgeID]bool{}
	for i := range rs {
		r := &rs[i]
		holder := r.Key()
		for _, rel := range r.Relations {
			other := g.Resolve(rel.Target)
			otherKey := normalizeRef(rel.Target)
			if other != nil {
				otherKey = other.Key()
			}
			from, to := holder, otherKey
			if rel.Incoming {
				from, to = otherKey, holder
			}
			if from == to {
				continue // self-references add nothing
			}
			id := edgeID{from, to, string(rel.Kind)}
			if seen[id] {
				continue
			}
			seen[id] = true

			if rel.Incoming {
				g.in[holder] = append(g.in[holder], Link{Kind: rel.Kind, Via: rel.Via, Ref: rel.Target, Resource: other})
				if other != nil {
					g.out[otherKey] = append(g.out[otherKey], Link{Kind: rel.Kind, Via: rel.Via, Ref: holder, Resource: r})
				}
			} else {
				g.out[holder] = append(g.out[holder], Link{Kind: rel.Kind, Via: rel.Via, Ref: rel.Target, Resource: other})
				if other != nil {
					g.in[otherKey] = append(g.in[otherKey], Link{Kind: rel.Kind, Via: rel.Via, Ref: holder, Resource: r})
				}
			}
		}
	}
	for _, m := range []map[string][]Link{g.out, g.in} {
		for k := range m {
			sortLinks(m[k])
		}
	}
	return g
}

func (g *Graph) index(ref, key string) {
	n := normalizeRef(ref)
	if n == "" {
		return
	}
	// First writer wins so an ambiguous alias resolves deterministically
	// (resources arrive in a stable order) instead of flapping.
	if _, taken := g.lookup[n]; !taken {
		g.lookup[n] = key
	}
}

// Resolve returns the scanned resource ref identifies, or nil.
func (g *Graph) Resolve(ref string) *Resource {
	if g == nil {
		return nil
	}
	if key, ok := g.lookup[normalizeRef(ref)]; ok {
		return g.byKey[key]
	}
	return nil
}

// Get returns the resource with the given Key, or nil.
func (g *Graph) Get(key string) *Resource {
	if g == nil {
		return nil
	}
	return g.byKey[key]
}

// Outgoing lists what the resource with key points at.
func (g *Graph) Outgoing(key string) []Link {
	if g == nil {
		return nil
	}
	return g.out[key]
}

// Incoming lists what points at the resource with key.
func (g *Graph) Incoming(key string) []Link {
	if g == nil {
		return nil
	}
	return g.in[key]
}

func sortLinks(ls []Link) {
	sort.SliceStable(ls, func(i, j int) bool {
		if ls[i].Kind != ls[j].Kind {
			return ls[i].Kind < ls[j].Kind
		}
		return linkLabel(ls[i]) < linkLabel(ls[j])
	})
}

func linkLabel(l Link) string {
	if l.Resource != nil {
		return l.Resource.Name
	}
	return l.Ref
}

// normalizeRef reduces the many spellings of one identifier to a single
// lookup key: ARNs lose version/alias qualifiers and sub-resource suffixes
// that still mean "this resource", DNS names and URLs are lowercased with
// scheme, trailing dots and paths removed.
func normalizeRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "arn:") {
		return normalizeARN(ref)
	}
	if strings.Contains(ref, "://") {
		// Queue URLs keep their path: it is what identifies the queue.
		if strings.Contains(ref, ".amazonaws.com/") && strings.Contains(ref, "sqs") {
			return strings.ToLower(strings.TrimSuffix(ref, "/"))
		}
		ref = ref[strings.Index(ref, "://")+3:]
		if i := strings.IndexAny(ref, "/?"); i >= 0 {
			ref = ref[:i]
		}
	}
	ref = strings.ToLower(strings.TrimSuffix(ref, "."))
	if i := strings.LastIndex(ref, ":"); i > 0 && !strings.Contains(ref[i:], ".") {
		ref = ref[:i] // host:port
	}
	// Route 53 alias records target load balancers as dualstack.<dns>.
	return strings.TrimPrefix(ref, "dualstack.")
}

func normalizeARN(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 6 {
		return arn
	}
	service, resource := parts[2], parts[5]
	switch service {
	case "lambda":
		// function:name[:qualifier] → function:name
		if seg := strings.Split(resource, ":"); len(seg) > 2 && seg[0] == "function" {
			resource = seg[0] + ":" + seg[1]
		}
	case "dynamodb":
		// table/name/stream/2024-… → table/name
		if i := strings.Index(resource, "/stream/"); i >= 0 {
			resource = resource[:i]
		}
	case "states":
		// execution/version ARNs → stateMachine:name
		if seg := strings.Split(resource, ":"); len(seg) > 2 && seg[0] == "stateMachine" {
			resource = seg[0] + ":" + seg[1]
		}
	case "elasticloadbalancing":
		// listener/app/name/id/listenerid → loadbalancer/app/name/id
		if strings.HasPrefix(resource, "listener/") {
			seg := strings.Split(resource, "/")
			if len(seg) >= 4 {
				resource = "loadbalancer/" + strings.Join(seg[1:4], "/")
			}
		}
	}
	parts[5] = resource
	return strings.Join(parts, ":")
}
