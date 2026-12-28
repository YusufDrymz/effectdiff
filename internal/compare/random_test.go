package compare

import "testing"

func TestRandomRecords(t *testing.T) {
	list := func(records string) []answer { return one(ok("[" + records + "]")) }
	const tea, milk, rice = `{"id":2,"name":"tea","stock":100}`, `{"id":4,"name":"milk","stock":100}`, `{"id":1,"name":"rice","stock":98}`
	check(t, []comparisonTest{
		// The stock of the first two is equal by chance.
		{"another record", list(tea), list(milk), list(rice), nil},
		{"nested values", list(`{"id":2,"name":"tea","shop":{"city":"Bursa"},"tags":[1]}`), list(`{"id":4,"name":"milk","shop":{"city":"Bursa"},"tags":[1]}`), list(`{"id":1,"name":"rice","shop":{"city":"Van"},"tags":[]}`), nil},
		{"a field is gone", list(tea), list(milk), list(`{"id":1,"name":"rice"}`), []string{"field_missing: $[].stock is gone, was 100"}},
		// A random id alone does not make it another record.
		{"random number", one(ok(`{"id":81723,"total":35}`)), one(ok(`{"id":55120,"total":35}`)), one(ok(`{"id":90311,"total":10}`)), []string{"value: $.total: 35 → 10"}},
		{"generated id", one(ok(`{"id":"0b7ad5a2-9a0f-4f57-8d2c-1f1c9d1b0a01","total":35,"at":"NOW"}`)), one(ok(`{"id":"0b7ad5a2-9a0f-4f57-8d2c-1f1c9d1b0a02","total":35,"at":"NOW"}`)),
			one(ok(`{"id":"0b7ad5a2-9a0f-4f57-8d2c-1f1c9d1b0a03","total":10,"at":"NOW"}`)), []string{"value: $.total: 35 → 10"}},
	})
}
