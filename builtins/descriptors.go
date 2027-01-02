package builtins

import (
	"fmt"
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

type Visibility uint8

const (
	Public Visibility = iota + 1
	Hidden
)

// EffectPolicy says whether a builtin can cross the irreversible-effect
// boundary, and who crosses it.
type EffectPolicy uint8

const (
	// Transactional calls do all their work in the task's transaction or after
	// its commit, so a lost attempt can always run again.
	Transactional EffectPolicy = iota + 1
	// Irreversible calls cross the boundary in dispatch, before the
	// implementation runs.
	Irreversible
	// Gated calls act on the database only, but some of them cannot stage
	// that work: they take the commit gate (beforeCoarse, enterGate) and keep
	// it until the slice commits.
	Gated
	// ImplementationOwned calls cross the boundary themselves, after the
	// checks that can refuse the call.
	ImplementationOwned
)

// Boundary says what crossing the irreversible-effect boundary does to the
// task's slice. Every Irreversible and ImplementationOwned descriptor names
// one, and no other descriptor has one.
type Boundary uint8

const (
	// SplitSlice commits the slice's work so far, runs the operation with no
	// snapshot or gate held, and continues in a new slice. Where the VM cannot
	// be checkpointed the call holds the gate instead.
	SplitSlice Boundary = iota + 1
	// HoldGate takes the exclusive commit gate until the slice commits, so no
	// other task can commit meanwhile. It is for operations that belong to
	// the slice, or that end at once.
	HoldGate
)

// external reports whether the builtin acts on something outside the store.
func (e EffectPolicy) external() bool { return e == Irreversible || e == ImplementationOwned }

// Determinism describes the inputs needed to reproduce a builtin's result.
type Determinism uint8

const (
	Pure     Determinism = iota + 1 // Arguments only.
	Snapshot                        // Arguments and the task's store transaction.
	Ambient                         // May depend on inputs outside the transaction.
)

// Signature describes public argument admission. ArgTypes checks the positional
// prefix; an omitted variadic tail admits any type, as MOO registration does.
// Alternatives express exceptional positional unions without a name switch.
type Signature struct {
	MinArgs, MaxArgs int64
	ArgTypes         []int64
	Alternatives     map[int][]int64
	VariadicType     *int64
	PlainArityError  bool
	// PromotedFloat: under PROMOTE_NUMBERS each FLOAT position admits INT and
	// function_info reports it numeric, as the Mongoose fork registers these
	// math builtins TYPE_NUMERIC (numbers.cc register_numbers).
	PromotedFloat bool
	// IncarnationArgs are optional trailing positions admitted, and reported
	// by function_info, only under VALID_INCARNATION: the Mongoose fork
	// registers valid(ANY [, STR]) where stock Toast registers valid(ANY).
	IncarnationArgs []int64
}

// optionSignature returns the signature admitted while the runtime option it
// names is on (optionEnabled): FLOAT positions numeric (-2) when
// PromotedFloat, IncarnationArgs appended as optional positions. It is nil
// when the signature names no option.
func (s Signature) optionSignature() *Signature {
	if !s.PromotedFloat && len(s.IncarnationArgs) == 0 {
		return nil
	}
	p := cloneSignature(&s)
	if s.PromotedFloat {
		for i, t := range p.ArgTypes {
			if t == int64(types.TYPE_FLOAT) {
				p.ArgTypes[i] = argNumeric
			}
		}
	}
	p.MaxArgs += int64(len(s.IncarnationArgs))
	p.ArgTypes = append(p.ArgTypes, s.IncarnationArgs...)
	p.PromotedFloat = false
	p.IncarnationArgs = nil
	return &p
}

// optionEnabled reports whether the runtime option this signature names is on.
func (s *Signature) optionEnabled(o *config.Options) bool {
	return (s.PromotedFloat && o.PromoteNumbers) || (len(s.IncarnationArgs) > 0 && o.ValidIncarnation)
}

// Descriptor is the complete construction input for one builtin. Construction
// copies metadata; callers cannot mutate the resulting registry through it.
type Descriptor struct {
	Name           string
	Implementation BuiltinFunc
	Signature      *Signature
	Visibility     Visibility
	Effect         EffectPolicy
	Boundary       Boundary
	Determinism    Determinism
	LineSync       bool
	// Repeatable marks a call that only reads: making it again, or making it
	// and discarding the result, changes nothing a task can observe. It never
	// suspends, pushes a frame, calls a verb or charges ticks, and does not
	// depend on the caller's line or remaining ticks. A Pure builtin is
	// repeatable without the mark.
	Repeatable bool
	// Frameless marks a repeatable call that depends only on its arguments,
	// the task's Context and the transaction, never on the activation stack.
	// The VM may run it for a verb that has no frame of its own.
	Frameless   bool
	Capability  config.Capabilities
	unavailable bool
	// Like Pure except for the runtime options and output quotas in the
	// memo key. Bind this promise to the implementation, not the name.
	memoImplementation BuiltinFunc
	skipMemo           bool // Pure but already cached, or never produces an ordinary value.
}

// function describes ordinary public, transactional core functions. These
// helpers run only while assembling a catalog; dispatch still reads the single
// validated signature and implementation stored in its existing entry.
func function(name string, determinism Determinism, fn BuiltinFunc, minArgs, maxArgs int64, argTypes ...int64) Descriptor {
	return Descriptor{Name: name, Implementation: fn,
		Signature:  &Signature{MinArgs: minArgs, MaxArgs: maxArgs, ArgTypes: argTypes},
		Visibility: Public, Effect: Transactional, Determinism: determinism, Capability: config.Core}
}

func (d Descriptor) gated() Descriptor { d.Effect = Gated; return d }
func (d Descriptor) withEffect(effect EffectPolicy, boundary Boundary) Descriptor {
	d.Effect, d.Boundary = effect, boundary
	return d
}
func (d Descriptor) withCapability(capability config.Capabilities) Descriptor {
	d.Capability = capability
	return d
}
func (d Descriptor) hidden() Descriptor     { d.Visibility = Hidden; return d }
func (d Descriptor) repeatable() Descriptor { d.Repeatable = true; return d }
func (d Descriptor) frameless() Descriptor  { d.Frameless = true; return d.repeatable() }
func (d Descriptor) uncached() Descriptor   { d.skipMemo = true; return d }
func (d Descriptor) memoized() Descriptor {
	d.memoImplementation = d.Implementation
	return d.repeatable()
}
func (d Descriptor) withLineSync() Descriptor { d.LineSync = true; return d }
func (d Descriptor) plainArityError() Descriptor {
	sig := cloneSignature(d.Signature)
	sig.PlainArityError = true
	d.Signature = &sig
	return d
}
func (d Descriptor) incarnationArgs(argTypes ...int64) Descriptor {
	sig := cloneSignature(d.Signature)
	sig.IncarnationArgs = argTypes
	d.Signature = &sig
	return d
}
func (d Descriptor) promotedFloat() Descriptor {
	sig := cloneSignature(d.Signature)
	sig.PromotedFloat = true
	d.Signature = &sig
	return d
}

func (d Descriptor) validate() error {
	bad := func(why string) error { return fmt.Errorf("builtin %q: %s", d.Name, why) }
	if d.Name == "" || strings.ToLower(d.Name) != d.Name || strings.ContainsAny(d.Name, " \t\r\n") {
		return bad("invalid name")
	}
	for i, c := range d.Name {
		if c != '_' && (c < 'a' || c > 'z') && (i == 0 || c < '0' || c > '9') {
			return bad("invalid identifier")
		}
	}
	if d.Implementation == nil && !d.unavailable {
		return bad("missing implementation")
	}
	if d.Signature == nil {
		return bad("missing signature")
	}
	if d.Visibility != Public && d.Visibility != Hidden {
		return bad("invalid visibility")
	}
	if d.Effect < Transactional || d.Effect > ImplementationOwned {
		return bad("invalid effect policy")
	}
	if d.Effect.external() != (d.Boundary == SplitSlice || d.Boundary == HoldGate) {
		return bad("an effect outside the store, and only that, names its boundary")
	}
	if d.Determinism < Pure || d.Determinism > Ambient {
		return bad("invalid determinism")
	}
	if d.Capability == 0 || d.Capability & ^config.DefaultCapabilities() != 0 {
		return bad("invalid capability")
	}
	s := d.Signature
	if s.MinArgs < 0 || s.MaxArgs < -1 || (s.MaxArgs >= 0 && s.MaxArgs < s.MinArgs) {
		return bad("invalid arity")
	}
	if s.MaxArgs >= 0 && int64(len(s.ArgTypes)) != s.MaxArgs {
		return bad("incomplete positional signature")
	}
	if s.MaxArgs == -1 && int64(len(s.ArgTypes)) > s.MinArgs {
		return bad("variadic prefix exceeds required arity")
	}
	for _, typ := range s.ArgTypes {
		if !validArgType(typ) {
			return bad("invalid argument type")
		}
	}
	for index, alternatives := range s.Alternatives {
		if index < 0 || index >= len(s.ArgTypes) || len(alternatives) == 0 {
			return bad("invalid positional alternatives")
		}
		for _, typ := range alternatives {
			if !validArgType(typ) {
				return bad("invalid alternative type")
			}
		}
	}
	if s.VariadicType != nil && (s.MaxArgs != -1 || !validArgType(*s.VariadicType)) {
		return bad("invalid variadic type")
	}
	if len(s.IncarnationArgs) > 0 && s.MaxArgs == -1 {
		return bad("incarnation arguments on a variadic signature")
	}
	if len(s.IncarnationArgs) > 0 && s.PromotedFloat {
		// One signature names at most one runtime option (optionEnabled).
		return bad("incarnation arguments on a promoted float signature")
	}
	for _, typ := range s.IncarnationArgs {
		if !validArgType(typ) {
			return bad("invalid incarnation argument type")
		}
	}
	return nil
}

func validArgType(t int64) bool {
	switch t {
	case argFlag, argNumeric, argAny, 0, 1, 2, 3, 4, 9, 10, 12, 13, 14:
		return true
	}
	return false
}

func cloneSignature(s *Signature) Signature {
	copy := *s
	copy.ArgTypes = slices.Clone(s.ArgTypes)
	copy.IncarnationArgs = slices.Clone(s.IncarnationArgs)
	copy.Alternatives = make(map[int][]int64, len(s.Alternatives))
	for i, alternatives := range s.Alternatives {
		copy.Alternatives[i] = slices.Clone(alternatives)
	}
	if s.VariadicType != nil {
		tail := *s.VariadicType
		copy.VariadicType = &tail
	}
	return copy
}

// NewRegistryFromDescriptors validates all descriptors, including disabled
// families. Descriptor order defines deterministic IDs; disabled entries leave
// holes so capability filtering cannot reinterpret previously compiled IDs.
func NewRegistryFromDescriptors(capabilities config.Capabilities, descriptors []Descriptor) (*Registry, error) {
	if capabilities & ^config.DefaultCapabilities() != 0 {
		return nil, fmt.Errorf("unknown builtin capabilities")
	}
	seen := make(map[string]bool, len(descriptors))
	for _, d := range descriptors {
		if err := d.validate(); err != nil {
			return nil, err
		}
		if seen[d.Name] {
			return nil, fmt.Errorf("duplicate builtin %q", d.Name)
		}
		seen[d.Name] = true
	}
	if len(descriptors) > 1<<16 {
		return nil, fmt.Errorf("builtin ID layout has %d entries; limit is 65536", len(descriptors))
	}
	r := &Registry{funcs: make(map[string]BuiltinFunc), nameToID: make(map[string]int)}
	var reserved map[string]int
	for _, d := range descriptors {
		if !d.unavailable && capabilities&d.Capability == d.Capability {
			r.install(d)
		} else {
			if d.unavailable && capabilities&d.Capability == d.Capability {
				if reserved == nil {
					reserved = make(map[string]int)
				}
				reserved[d.Name] = len(r.entries)
			}
			r.entries = append(r.entries, nil)
		}
	}
	pure := make([]bool, len(descriptors))
	for i, d := range descriptors {
		pure[i] = r.entries[i] != nil && d.Determinism == Pure && d.Effect == Transactional
	}
	r.sourceCompiler = compiler.NewWithBuiltinEffects(r.nameToID, reserved, pure)
	r.prepareFunctionInfo()
	return r, nil
}

// Presence reports availability from the actual constructed registry, including
// hidden callable extensions. It does not describe runtime permissions.
func (r *Registry) Presence() map[string]any {
	features := make(map[string]any, len(r.entries))
	for _, entry := range r.entries {
		if entry != nil {
			features["builtin."+entry.name] = "present"
		}
	}
	return features
}
