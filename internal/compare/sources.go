package compare

import "strings"

// names holds what to call a dependency, for those that share their kind with
// another one. With a single database the name says nothing, and leaving it out
// keeps the fingerprints of accepted differences.
type names map[string]string

func sharedNames(dependencies []string) names {
	kinds := map[string]int{}
	for _, key := range dependencies {
		kind, _, _ := strings.Cut(key, ".")
		kinds[kind]++
	}
	out := names{}
	for _, key := range dependencies {
		// Calls name the service they go to already.
		if kind, name, _ := strings.Cut(key, "."); kind != "http" && kinds[kind] > 1 {
			out[key] = name
		}
	}
	return out
}

// rename makes the dependency part of what q is matched and reported by, so
// that a write to the wrong database is not the same write.
func (n names) rename(q *query, source string) *query {
	name := n[source]
	if name == "" {
		return q
	}
	s := *q.shape // shared by all executions of the statement
	s.text = name + ": " + s.text
	if s.table != "" {
		s.table = name + ":" + s.table
	}
	q.shape = &s
	return q
}
