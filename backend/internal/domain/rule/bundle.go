package rule

import (
	"fmt"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/content"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
)

// Bundle is a compiled, verified, immutable content bundle.
//
// It is built once by Load and never mutated. That is what makes ADR-0009 §2.5
// true — the one piece of in-memory state a cell holds is this, it is immutable,
// version-identified and swapped atomically, so any replica can serve any
// request for its cell.
type Bundle struct {
	id        string
	digest    string
	irVersion int
	pack      content.PackID

	nodes map[NodeID]Node
	// order is the topological order Load computed. Evaluation walks it rather
	// than recursing, so evaluation cost is bounded by the node count and there
	// is no stack to overflow on deep content.
	order []NodeID
	// roots are the nodes whose results a determination reads.
	roots []NodeID

	moneyConsts    map[string]fiscal.Money
	rateConsts     map[string]fiscal.Rate
	quantityConsts map[string]fiscal.Quantity
	stringConsts   map[string]string

	fiscal *content.FiscalProfile

	// taxation is the compiled location-aware content, or nil for a bundle
	// whose determinations are the rule graph's alone.
	taxation *taxation.Engine
}

// Taxation returns the bundle's location-aware engine, or nil for a bundle
// without a taxation profile. The engine is immutable, like the bundle.
func (b *Bundle) Taxation() *taxation.Engine { return b.taxation }

// HasRules reports whether the bundle carries a rule graph to evaluate
// named inputs against. A taxation-only bundle does not, and a request
// shaped for one is refused rather than evaluated against nothing.
func (b *Bundle) HasRules() bool { return len(b.nodes) > 0 }

// Fiscal returns the bundle's fiscal profile, or nil for a bundle with none.
// The value is a copy; a bundle is immutable once loaded.
func (b *Bundle) Fiscal() *content.FiscalProfile {
	if b.fiscal == nil {
		return nil
	}
	f := b.fiscal.Normalize()
	return &f
}

// ID returns the bundle identity recorded in every decision.
func (b *Bundle) ID() string { return b.id }

// Digest returns the bundle's content digest (ADR-0011 §2.3).
func (b *Bundle) Digest() string { return b.digest }

// Pack returns the pack the bundle says it is a release of, and "" for a bundle
// that names none. Nothing is evaluated with it.
func (b *Bundle) Pack() content.PackID { return b.pack }

// IRVersion returns the instruction-set version the bundle was compiled for.
func (b *Bundle) IRVersion() int { return b.irVersion }

// NodeCount reports the size of the graph, for telemetry.
func (b *Bundle) NodeCount() int { return len(b.nodes) }

// AccumulatorKeys reports every accumulator the bundle's evaluation reads,
// sorted.
//
// ZTAX-DET-REQ-0002: every accumulator is read before evaluation begins, and
// the evaluator never queries. That needs the read set to be known before the
// evaluator runs — which it is, because it is a property of the compiled
// graph rather than of the data. The caller reads exactly these, passes them
// in, and records them in the envelope.
func (b *Bundle) AccumulatorKeys() []string {
	seen := map[string]bool{}
	for _, n := range b.nodes {
		if n.Op == OpAccumulator {
			seen[n.Field] = true
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Manifest is the wire form of a bundle, as the content plane signs it.
type Manifest struct {
	BundleID  string   `json:"bundleId"`
	Digest    string   `json:"digest"`
	IRVersion int      `json:"irVersion"`
	Nodes     []Node   `json:"nodes"`
	Roots     []NodeID `json:"roots"`
	// Constants are canonical decimal strings with their currency or unit, so
	// a constant pool cannot smuggle a float into content.
	Constants []Constant `json:"constants"`
	// Pack is what this bundle is a release of: pack identity and version,
	// package level, dependencies, sources and permitted deployments
	// (ZTAX-CONT-001 §11, ZTAX-SRC-REQ-0049). It is signed with the rest of the
	// manifest.
	//
	// Optional, and absent from the canonical bytes when nil, so that a bundle
	// compiled before packs existed still decodes, re-encodes to the same bytes
	// and verifies. Load keeps only the pack's id, to report which pack a cell
	// runs: what a pack depends on and whom it may be distributed to are release
	// questions, answered before the bundle is signed, and the evaluator has no
	// use for any of it.
	Pack *content.PackManifest `json:"pack,omitempty"`
	// Fiscal is what a committed decision does beyond being recorded: the
	// accumulators it contributes to and how it posts to the Tax Control
	// Subledger. Optional, and absent from the canonical bytes when nil, for
	// the reason Pack is.
	Fiscal *content.FiscalProfile `json:"fiscal,omitempty"`
	// Taxation is the location-aware content: the jurisdiction graph, situs
	// rules, regimes and effective-dated components a document is determined
	// against (internal/domain/taxation). Optional, and absent from the
	// canonical bytes when nil, for the reason Pack is.
	Taxation *taxation.Profile `json:"taxation,omitempty"`
}

// Constant is one entry in the pool.
type Constant struct {
	Name  string `json:"name"`
	Type  Type   `json:"type"`
	Value string `json:"value"`
	// Currency for MONEY, Unit for QUANTITY, Basis for RATE.
	Currency string `json:"currency,omitempty"`
	Unit     string `json:"unit,omitempty"`
	Basis    string `json:"basis,omitempty"`
}

// Load verifies a manifest and builds an immutable bundle.
//
// ADR-0005 §2.6's sequence, in order, and every step is fatal to the whole
// bundle: verify IR compatibility, type-check every node, resolve every
// reference, check the graph is acyclic. There is no partial activation — a
// bundle that fails any step is rejected whole, and the caller keeps the
// bundle it already had.
//
// Signature verification is the one step not here: it is a KMS call
// (ADR-0017 §2.6) and belongs at the boundary that fetches the bundle, so that
// this package stays free of I/O and stays testable without a key.
func Load(m Manifest) (*Bundle, error) {
	if m.BundleID == "" || m.Digest == "" {
		return nil, fmt.Errorf("rule: bundle names no id or digest")
	}
	if m.IRVersion < MinSupportedIRVersion || m.IRVersion > IRVersion {
		// Refuse rather than degrade (ADR-0005 §2.8). A runtime that executed
		// a bundle it only partly understands would produce decisions nobody
		// can replay.
		return nil, fmt.Errorf("rule: bundle requires IR version %d, this runtime supports %d to %d",
			m.IRVersion, MinSupportedIRVersion, IRVersion)
	}
	if len(m.Nodes) == 0 && m.Taxation == nil {
		return nil, fmt.Errorf("rule: bundle %s has no nodes and no taxation profile", m.BundleID)
	}

	b := &Bundle{
		id:             m.BundleID,
		digest:         m.Digest,
		irVersion:      m.IRVersion,
		nodes:          make(map[NodeID]Node, len(m.Nodes)),
		roots:          append([]NodeID(nil), m.Roots...),
		moneyConsts:    map[string]fiscal.Money{},
		rateConsts:     map[string]fiscal.Rate{},
		quantityConsts: map[string]fiscal.Quantity{},
		stringConsts:   map[string]string{},
	}

	for _, c := range m.Constants {
		if err := b.addConstant(c); err != nil {
			return nil, err
		}
	}

	for _, n := range m.Nodes {
		if err := n.validate(); err != nil {
			return nil, err
		}
		if _, dup := b.nodes[n.ID]; dup {
			return nil, fmt.Errorf("rule: bundle %s declares node %s twice", m.BundleID, n.ID)
		}
		b.nodes[n.ID] = n
	}

	// Every reference resolves, including constants. A dangling reference found
	// at evaluation time would be a defect discovered by a customer.
	for _, n := range b.nodes {
		for _, arg := range n.Args {
			if _, ok := b.nodes[arg]; !ok {
				return nil, fmt.Errorf("rule: node %s references unknown node %s", n.ID, arg)
			}
		}
		if n.Op == OpConst && !b.hasConstant(n.Const, n.Type) {
			return nil, fmt.Errorf("rule: node %s references unknown %s constant %q", n.ID, n.Type, n.Const)
		}
	}
	for _, r := range b.roots {
		if _, ok := b.nodes[r]; !ok {
			return nil, fmt.Errorf("rule: bundle %s names unknown root %s", m.BundleID, r)
		}
	}

	order, err := topoSort(b.nodes)
	if err != nil {
		return nil, err
	}
	b.order = order
	if m.Pack != nil {
		b.pack = m.Pack.ID
	}
	if m.Taxation != nil {
		// Compiled here, with the graph, so a bundle whose taxation content
		// is incoherent is refused whole and the cell keeps the bundle it had
		// (ADR-0005 §2.6).
		if b.taxation, err = taxation.Compile(*m.Taxation); err != nil {
			return nil, fmt.Errorf("rule: bundle %s: %w", m.BundleID, err)
		}
	}
	if m.Fiscal != nil {
		if err := b.checkFiscal(*m.Fiscal); err != nil {
			return nil, err
		}
		f := m.Fiscal.Normalize()
		b.fiscal = &f
	}
	return b, nil
}

// checkFiscal refuses a fiscal profile that names what the graph does not
// have: an accumulator no rule reads, an input no rule takes, a slot no rule
// emits. A profile that bound a key nothing reads would record contributions
// to a total no decision ever consults.
func (b *Bundle) checkFiscal(f content.FiscalProfile) error {
	if err := f.Validate(); err != nil {
		return err
	}
	reads, inputs, emits := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, n := range b.nodes {
		switch n.Op {
		case OpAccumulator:
			reads[n.Field] = true
		case OpInput:
			if n.Type == TypeMoney {
				inputs[n.Field] = true
			}
		case OpEmit:
			if n.Type == TypeMoney {
				emits[n.Emit] = true
			}
		}
	}
	if b.taxation != nil {
		// A taxation decision emits each component's slot and the three
		// aggregates, all money in the document currency.
		for _, s := range b.taxation.Slots() {
			emits[s] = true
		}
	}
	for _, a := range f.Accumulators {
		if !reads[a.Read] {
			return fmt.Errorf("rule: fiscal profile binds accumulator %s, which no rule in bundle %s reads", a.Read, b.id)
		}
		if a.Contributes.Input != "" && !inputs[a.Contributes.Input] {
			return fmt.Errorf("rule: accumulator %s contributes input %s, which no rule reads as money", a.Read, a.Contributes.Input)
		}
		if a.Contributes.Emitted != "" && !emits[a.Contributes.Emitted] {
			return fmt.Errorf("rule: accumulator %s contributes slot %s, which no rule emits as money", a.Read, a.Contributes.Emitted)
		}
	}
	for _, o := range f.Obligations {
		for _, slot := range o.Assesses {
			if !emits[slot] {
				return fmt.Errorf("rule: obligation %s assesses slot %s, which no rule emits as money", o.ID, slot)
			}
		}
	}
	if f.Posting != nil {
		for _, l := range f.Posting.Lines {
			if !emits[l.Emitted] {
				return fmt.Errorf("rule: posting line on %s names slot %s, which no rule emits as money", l.Account, l.Emitted)
			}
		}
	}
	return nil
}

func (b *Bundle) addConstant(c Constant) error {
	if c.Name == "" {
		return fmt.Errorf("rule: constant has no name")
	}
	switch c.Type {
	case TypeMoney:
		m, err := fiscal.ParseMoney(c.Value, fiscal.Currency(c.Currency))
		if err != nil {
			return fmt.Errorf("rule: constant %q: %w", c.Name, err)
		}
		b.moneyConsts[c.Name] = m
	case TypeRate:
		r, err := fiscal.ParseRate(c.Value, fiscal.RateBasis(c.Basis))
		if err != nil {
			return fmt.Errorf("rule: constant %q: %w", c.Name, err)
		}
		b.rateConsts[c.Name] = r
	case TypeQuantity:
		q, err := fiscal.ParseQuantity(c.Value, fiscal.Unit(c.Unit))
		if err != nil {
			return fmt.Errorf("rule: constant %q: %w", c.Name, err)
		}
		b.quantityConsts[c.Name] = q
	case TypeString, TypeReason:
		b.stringConsts[c.Name] = c.Value
	default:
		return fmt.Errorf("rule: constant %q has unknown type %q", c.Name, c.Type)
	}
	return nil
}

func (b *Bundle) hasConstant(name string, t Type) bool {
	switch t {
	case TypeMoney:
		_, ok := b.moneyConsts[name]
		return ok
	case TypeRate:
		_, ok := b.rateConsts[name]
		return ok
	case TypeQuantity:
		_, ok := b.quantityConsts[name]
		return ok
	case TypeString, TypeReason:
		_, ok := b.stringConsts[name]
		return ok
	}
	return false
}

// topoSort orders the graph and proves it is acyclic.
//
// Kahn's algorithm, with the ready set kept sorted. The sort is not cosmetic:
// Go's map iteration order is randomised, and an evaluation order that varied
// between processes would make the execution trace vary between replicas for
// one input. ADR-0005 §2.4 requires map iteration never to be observable, and
// this is the place it would otherwise leak.
func topoSort(nodes map[NodeID]Node) ([]NodeID, error) {
	indegree := make(map[NodeID]int, len(nodes))
	dependents := make(map[NodeID][]NodeID, len(nodes))

	for id := range nodes {
		if _, seen := indegree[id]; !seen {
			indegree[id] = 0
		}
	}
	for id, n := range nodes {
		for _, arg := range n.Args {
			indegree[id]++
			dependents[arg] = append(dependents[arg], id)
		}
	}

	ready := make([]NodeID, 0, len(nodes))
	for id, d := range indegree {
		if d == 0 {
			ready = append(ready, id)
		}
	}
	sort.Slice(ready, func(i, j int) bool { return ready[i] < ready[j] })

	order := make([]NodeID, 0, len(nodes))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		order = append(order, id)

		next := dependents[id]
		sort.Slice(next, func(i, j int) bool { return next[i] < next[j] })
		for _, d := range next {
			indegree[d]--
			if indegree[d] == 0 {
				ready = append(ready, d)
				sort.Slice(ready, func(i, j int) bool { return ready[i] < ready[j] })
			}
		}
	}

	if len(order) != len(nodes) {
		// The remaining nodes are exactly those in a cycle. Naming one is more
		// useful to a content author than saying "there is a cycle".
		var stuck []NodeID
		for id, d := range indegree {
			if d > 0 {
				stuck = append(stuck, id)
			}
		}
		sort.Slice(stuck, func(i, j int) bool { return stuck[i] < stuck[j] })
		return nil, fmt.Errorf("rule: bundle is cyclic; %d nodes unreachable, including %s", len(stuck), stuck[0])
	}
	return order, nil
}

// Holder publishes a bundle by atomic pointer swap (ADR-0005 §2.6).
//
// Load, verification and graph construction all happen before the swap, so no
// request blocks on any of it and no request ever sees a half-built bundle. A
// replacement that fails verification never reaches Publish, so the runtime
// keeps serving the bundle it already had.
type Holder struct{ current atomic.Pointer[Bundle] }

// Publish makes b the active bundle.
func (h *Holder) Publish(b *Bundle) { h.current.Store(b) }

// Current returns the active bundle, or nil if none has been published. A nil
// result is CategoryUnavailable rather than an internal error: a cell that has
// not yet loaded content will, and retry is genuinely safe.
func (h *Holder) Current() *Bundle { return h.current.Load() }

// Library holds every verified bundle a cell may be asked to replay against,
// by digest.
//
// A replay evaluates against the bundle the decision names, never the active
// one (ZTAX-DET-REQ-0030 makes the same point for adjustments): a decision
// made last month under last month's content must replay under last month's
// content, even though the cell now serves this month's. The Holder answers
// "what runs now"; the Library answers "what ran then".
//
// Bundles enter only after full verification by the content loader, so
// nothing reachable from here is unsigned.
type Library struct {
	mu      sync.RWMutex
	bundles map[string]*Bundle
}

// Add records a verified bundle under its digest.
func (l *Library) Add(b *Bundle) {
	if b == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bundles == nil {
		l.bundles = map[string]*Bundle{}
	}
	l.bundles[b.digest] = b
}

// ByDigest returns the bundle with this digest, if the library holds it.
func (l *Library) ByDigest(digest string) (*Bundle, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	b, ok := l.bundles[digest]
	return b, ok
}
