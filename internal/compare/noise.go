package compare

import "slices"

// noise is what differs between two runs of base, by path. Elements of a list
// share a path.
type noise struct {
	value    map[string]bool // the value changes, type and presence still count
	presence map[string]bool // not always there, or of another type
	order    map[string]bool // elements come in any order
	// random values that are not references to a known record
	random map[string]bool
	// chance is set when something meaningful is random, not just a token
	chance bool
}

func (n *noise) learn(p *pair, path, name string, x, y any) {
	if typeOf(x) != typeOf(y) {
		n.presence[path] = true
		return
	}
	switch x := x.(type) {
	case map[string]any:
		y := y.(map[string]any)
		for key, v := range x {
			if w, ok := y[key]; ok {
				n.learn(p, path+"."+key, key, v, w)
			} else {
				n.presence[path+"."+key] = true
			}
		}
		for key := range y {
			if _, ok := x[key]; !ok {
				n.presence[path+"."+key] = true
			}
		}
		if otherRecord(p, x, y) {
			n.anyRecord(path, x)
			n.anyRecord(path, y)
		}
	case []any:
		y := y.([]any)
		if len(x) != len(y) {
			n.presence[path+"[]"] = true
		}
		d := &jsonDiff{p, n, nil}
		pairs, restX, restY := d.elements(path+"[]", name, x, y)
		if len(restX) == 0 && len(restY) == 0 && !slices.IsSorted(pairs) {
			n.order[path] = true
			return
		}
		for i := range min(len(x), len(y)) {
			n.learn(p, path+"[]", name, x[i], y[i])
		}
	default:
		if s, t := leaf(x), leaf(y); !p.same(name, s, t) {
			n.value[path], n.random[path] = true, true
			n.chance = n.chance || !isNonce(s)
		} else if s != t && p.ids[s][t] {
			n.value[path] = true
		}
	}
}

// otherRecord recognizes a record that was picked at random: it has another id,
// and another field differs as well. A field that happens to be equal in both
// says nothing then, the next record can have another value.
func otherRecord(p *pair, x, y map[string]any) bool {
	differs := func(key string) bool {
		v, w := x[key], y[key]
		if t := typeOf(v); t != typeOf(w) || t != "string" && t != "number" && t != "boolean" {
			return false
		}
		s := leaf(v)
		return !p.same(key, s, leaf(w)) && !isUUID(s) && !isNonce(s) && !isTime(v)
	}
	if !differs("id") {
		return false
	}
	for key := range x {
		if key != "id" && differs(key) {
			return true
		}
	}
	return false
}

// anyRecord notes that all values below path come from a random record.
func (n *noise) anyRecord(path string, v any) {
	switch v := v.(type) {
	case map[string]any:
		for key, w := range v {
			n.anyRecord(path+"."+key, w)
		}
	case []any:
		n.presence[path+"[]"] = true
		for _, w := range v {
			n.anyRecord(path+"[]", w)
		}
	case nil:
	default:
		n.value[path], n.random[path] = true, true
	}
}
