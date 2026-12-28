package respwire

import "strings"

// Describe is what the package knows about a command without arguments.
func Describe(name string) Command {
	c, _ := newCommand(value{typ: '*', items: []value{{typ: '$', text: []byte(strings.ToUpper(name))}}})
	return c
}
