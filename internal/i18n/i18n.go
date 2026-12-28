// Package i18n holds the texts of the command line in the languages of the
// report page. The words are the ones of docs/glossary.md.
package i18n

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
)

// Lang is a language tag such as "tr" or "pt-BR".
type Lang string

// The languages.
const (
	EN   Lang = "en"
	TR   Lang = "tr"
	ES   Lang = "es"
	DE   Lang = "de"
	PTBR Lang = "pt-BR"
	ZHCN Lang = "zh-CN"
	JA   Lang = "ja"
	// Pseudo marks every text of the catalog, to find the ones that are not in it.
	Pseudo Lang = "en-XA"
)

// Languages are the ones a person can choose.
var Languages = []Lang{EN, TR, ES, DE, PTBR, ZHCN, JA}

var catalogs = map[Lang]*Messages{EN: &en, TR: &tr, ES: &es, DE: &de, PTBR: &ptBR, ZHCN: &zhCN, JA: &ja, Pseudo: pseudo(en)}

// For returns the texts of a language, English for an unknown one.
func For(l Lang) *Messages {
	if m, ok := catalogs[l]; ok {
		return m
	}
	return &en
}

type selection struct {
	lang     Lang
	explicit bool
}

// The language is a property of the process. Passing it through every function
// that may print would touch most of them for nothing.
var current atomic.Pointer[selection]

// Use sets the language of T. explicit says that a person asked for it.
func Use(l Lang, explicit bool) { current.Store(&selection{l, explicit}) }

// T returns the texts of the language in use, English before Use.
func T() *Messages {
	if s := current.Load(); s != nil {
		return For(s.lang)
	}
	return &en
}

// Chosen is the language a person asked for, empty if it only follows the system.
func Chosen() Lang {
	if s := current.Load(); s != nil && s.explicit {
		return s.lang
	}
	return ""
}

// Names lists the languages for messages.
func Names() string {
	names := make([]string, len(Languages))
	for i, l := range Languages {
		names[i] = string(l)
	}
	return strings.Join(names, ", ")
}

// parse reads tags and locale names, "pt_PT.UTF-8" counts as pt-BR like on the
// report page.
func parse(tag string) (Lang, bool) {
	tag, _, _ = strings.Cut(tag, ".")
	tag, _, _ = strings.Cut(tag, "@")
	wanted := strings.ReplaceAll(tag, "_", "-")
	all := append(slices.Clone(Languages), Pseudo)
	for _, l := range all {
		if strings.EqualFold(string(l), wanted) {
			return l, true
		}
	}
	primary, _, _ := strings.Cut(wanted, "-")
	for _, l := range Languages {
		if p, _, _ := strings.Cut(string(l), "-"); strings.EqualFold(p, primary) {
			return l, true
		}
	}
	return "", false
}

// Choose picks the language: the flag, then EFFECTDIFF_LANG, then the locale of
// the system. In CI the locale is ignored, logs are read by many people.
// An unknown flag is an error, an unknown variable is skipped.
func Choose(flag string, getenv func(string) string) (l Lang, explicit bool, err error) {
	if flag != "" {
		if l, ok := parse(flag); ok {
			return l, true, nil
		}
		return EN, false, fmt.Errorf("%s", F(T().Common.UnknownLanguage, "name", fmt.Sprintf("%q", flag), "list", Names()))
	}
	if l, ok := parse(getenv("EFFECTDIFF_LANG")); ok {
		return l, true, nil
	}
	if getenv("CI") == "true" {
		return EN, false, nil
	}
	// The first of these that is set wins, also when it is "C".
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if value := getenv(name); value != "" {
			if l, ok := parse(value); ok && l != Pseudo {
				return l, false, nil
			}
			break
		}
	}
	return EN, false, nil
}
