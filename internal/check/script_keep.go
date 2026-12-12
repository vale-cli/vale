package check

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vale-cli/tengo/v2"
)

// kept is what scripts have worked out about a text and left for each
// other: a rule that reads a block's words need not split it again because
// the rule before it did. It holds the newest values up to a size, which
// is the blocks of the files being read now.
var kept = keptValues{limit: keptLimit}

// keptLimit is how much is kept, counted in values: every string, number,
// list and map in what a script keeps is one.
const keptLimit = 4 << 20

type keptKey struct{ name, text string }

type keptValues struct {
	mu     sync.Mutex
	limit  int
	values map[keptKey]tengo.Object
	order  []keptKey
	sizes  map[keptKey]int
	size   int
	// making is the values a run was told are not kept, and so is working
	// out: the runs that ask after it wait for it.
	making map[keptKey]*making
	// waited is how many values are being worked out, for a run that
	// keeps nothing to ask nothing more.
	waited atomic.Int32
}

// making is a value on its way: by is the text its run was given, which
// is how the run is told from the others reading the same text.
type making struct {
	by   *tengo.String
	done chan struct{}
}

// keepWait is how long a run with no deadline of its own waits for a value
// another is working out before it works it out too.
var keepWait = 10 * time.Second

// deadlines is when each run must be done, by the text it was given. A run
// waits for a value until then: it could not finish later anyway, and a
// value slower to make than a fixed wait was made again by every rule.
var deadlines sync.Map

// waitFor is how long the run given by may wait.
func waitFor(by *tengo.String) time.Duration {
	if d, ok := deadlines.Load(by); ok {
		if at, isTime := d.(time.Time); isTime {
			return time.Until(at)
		}
	}
	return keepWait
}

// get is what is kept for key. When nothing is, the first run to ask is
// told so, and those after it wait for what it keeps.
func (k *keptValues) get(key keptKey, by *tengo.String) (tengo.Object, bool) {
	k.mu.Lock()
	v, ok := k.values[key]
	m := k.making[key]
	if !ok && m == nil {
		if k.making == nil {
			k.making = map[keptKey]*making{}
		}
		k.making[key] = &making{by: by, done: make(chan struct{})}
		k.waited.Add(1)
	}
	k.mu.Unlock()
	if ok || m == nil || m.by == by {
		return v, ok
	}

	timer := time.NewTimer(waitFor(by))
	select {
	case <-m.done:
	case <-timer.C:
	}
	timer.Stop()
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok = k.values[key]
	return v, ok
}

// abandon lets go of what the run given this text said it would keep and
// has not: a run that failed keeps nothing.
func (k *keptValues) abandon(by *tengo.String) {
	if k.waited.Load() == 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for key, m := range k.making {
		if m.by == by {
			close(m.done)
			delete(k.making, key)
			k.waited.Add(-1)
		}
	}
}

// forget lets go of everything kept for text.
func (k *keptValues) forget(text string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.values) == 0 {
		return
	}
	k.order = slices.DeleteFunc(k.order, func(key keptKey) bool {
		if key.text != text {
			return false
		}
		k.size -= k.sizes[key]
		delete(k.values, key)
		delete(k.sizes, key)
		return true
	})
}

// ForgetKept lets go of what scripts kept for a block once every rule has
// read it: held to the limit, a run's last blocks were most of its memory.
func ForgetKept(text string) { kept.forget(text) }

// put keeps value for key unless one is kept already, and returns what is.
func (k *keptValues) put(key keptKey, value tengo.Object, size int) tengo.Object {
	k.mu.Lock()
	defer k.mu.Unlock()
	if m := k.making[key]; m != nil {
		close(m.done)
		delete(k.making, key)
		k.waited.Add(-1)
	}
	if v, ok := k.values[key]; ok {
		return v
	}
	if k.values == nil {
		k.values = map[keptKey]tengo.Object{}
		k.sizes = map[keptKey]int{}
	}
	// The oldest go first, but never one kept for this text: a block too
	// large for the limit lost its paragraphs to its own words, and every
	// rule read them again.
	for k.size+size > k.limit {
		i := slices.IndexFunc(k.order, func(old keptKey) bool { return old.text != key.text })
		if i < 0 {
			break
		}
		old := k.order[i]
		k.size -= k.sizes[old]
		delete(k.values, old)
		delete(k.sizes, old)
		if i == 0 {
			k.order = k.order[1:]
		} else {
			k.order = slices.Delete(k.order, i, i+1)
		}
	}
	k.values[key] = value
	k.sizes[key] = size
	k.size += size
	k.order = append(k.order, key)
	return value
}

// errKeepsData is a value kept that is more than data.
var errKeepsData = errors.New("keep: a kept value is data, with no function in it")

// valeKept is `vale.kept(name, text)`: what a script kept for text under
// name, or undefined.
func valeKept(args ...tengo.Object) (tengo.Object, error) {
	key, err := keepKey(args, 2)
	if err != nil {
		return nil, err
	}
	by, _ := args[1].(*tengo.String)
	if v, ok := kept.get(key, by); ok {
		return v, nil
	}
	return tengo.UndefinedValue, nil
}

// valeKeep is `vale.keep(name, text, value)`: value is kept for the rules
// that read text after this one, and what is kept is returned, which is
// another rule's value when it was first. It cannot be written to.
func valeKeep(args ...tengo.Object) (tengo.Object, error) {
	key, err := keepKey(args, 3)
	if err != nil {
		return nil, err
	}
	// Another rule's value is what this one gets: copying its own is waste.
	if v, ok := kept.peek(key); ok {
		return v, nil
	}
	size := 0
	value, ok := frozenCopy(args[2], &size)
	if !ok {
		return nil, errKeepsData
	}
	return kept.put(key, value, size), nil
}

func keepKey(args []tengo.Object, n int) (keptKey, error) {
	if len(args) != n {
		return keptKey{}, tengo.ErrWrongNumArguments
	}
	name, ok := args[0].(*tengo.String)
	if !ok {
		return keptKey{}, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	text, ok := args[1].(*tengo.String)
	if !ok {
		return keptKey{}, tengo.ErrInvalidArgumentType{Name: "second", Expected: "string", Found: args[1].TypeName()}
	}
	return keptKey{name.Value, text.Value}, nil
}

// frozenCopy is a copy of a value of data that no script can change, or
// false for a value with anything else in it. size is added to by each
// value in it.
func frozenCopy(o tengo.Object, size *int) (tengo.Object, bool) {
	*size++
	switch o := o.(type) {
	case *tengo.Map:
		return frozenMap(o.Value, size)
	case *tengo.ImmutableMap:
		return frozenMap(o.Value, size)
	case *tengo.Array:
		return frozenArray(o.Value, size)
	case *tengo.ImmutableArray:
		return frozenArray(o.Value, size)
	case *tengo.String, *tengo.Int, *tengo.Float, *tengo.Bool, *tengo.Char, *tengo.Undefined:
		return o, true
	}
	return nil, false
}

func frozenMap(in map[string]tengo.Object, size *int) (tengo.Object, bool) {
	out := make(map[string]tengo.Object, len(in))
	for k, v := range in {
		f, ok := frozenCopy(v, size)
		if !ok {
			return nil, false
		}
		out[k] = f
	}
	return &tengo.ImmutableMap{Value: out}, true
}

func frozenArray(in []tengo.Object, size *int) (tengo.Object, bool) {
	out := make([]tengo.Object, len(in))
	for i, v := range in {
		f, ok := frozenCopy(v, size)
		if !ok {
			return nil, false
		}
		out[i] = f
	}
	return &tengo.ImmutableArray{Value: out}, true
}

// needs is what a rule said a text must hold for it to find anything: by
// the name a value is kept under, the keys one of which that value has.
type needs map[string][]string

// needing is the runs that may still say what their rule needs, by the
// text each was given.
var needing sync.Map

// peek is what is kept for key, with no wait for one on its way.
func (k *keptValues) peek(key keptKey) (tengo.Object, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.values[key]
	return v, ok
}

// met reports whether text may hold what n asks for: it does unless every
// value n names is kept for it and has none of the keys.
func (n needs) met(text string) bool {
	for name, keys := range n {
		v, ok := kept.peek(keptKey{name, text})
		if !ok {
			return true
		}
		m, isMap := v.(*tengo.ImmutableMap)
		if !isMap {
			return true
		}
		for _, key := range keys {
			if _, has := m.Value[key]; has {
				return true
			}
		}
	}
	return len(n) == 0
}

// valeNeeds is `vale.needs(name, text, keys)`: the rule finds nothing in a
// text whose value kept under name is a map with none of keys. What a
// rule's first run says stands for the rule, which is then not run on
// such a text.
func valeNeeds(args ...tengo.Object) (tengo.Object, error) {
	key, err := keepKey(args, 3)
	if err != nil {
		return nil, err
	}
	var keys []tengo.Object
	switch a := args[2].(type) {
	case *tengo.Array:
		keys = a.Value
	case *tengo.ImmutableArray:
		keys = a.Value
	default:
		return nil, tengo.ErrInvalidArgumentType{Name: "third", Expected: "array", Found: args[2].TypeName()}
	}
	said, _ := needing.Load(args[1])
	n, _ := said.(needs)
	if n == nil {
		return tengo.UndefinedValue, nil
	}
	for _, k := range keys {
		s, ok := k.(*tengo.String)
		if !ok {
			return nil, tengo.ErrInvalidArgumentType{Name: "third", Expected: "array of strings", Found: k.TypeName()}
		}
		n[key.name] = append(n[key.name], s.Value)
	}
	return tengo.UndefinedValue, nil
}
