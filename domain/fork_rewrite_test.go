package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// WithEnc puts a sealed text where the sealed whole of a stored value was:
// an object's "$enc" member (its clear head stays), or the string a value
// sealed whole is; any other value is not a sealed one and stays.
func TestWithEncReplacesTheSealedWholeOfAStoredValue(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	assert.JSONEq(t, `{"status":"idle","$enc":"new"}`, string(domain.WithEnc(raw(`{"status":"idle","$enc":"old"}`), "new")))
	assert.JSONEq(t, `"new"`, string(domain.WithEnc(raw(`"old"`), "new")))
	assert.JSONEq(t, `{"a":1}`, string(domain.WithEnc(raw(`{"a":1}`), "")), "no sealed text, no change")
	assert.JSONEq(t, `7`, string(domain.WithEnc(raw(`7`), "new")))
}

// A rewrite of a payload is a whole stored form (an object) or a sealed text
// (a JSON string, which goes where the sealed whole was).
func TestMergeRewriteTakesAWholeObjectOrASealedText(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	assert.JSONEq(t, `{"kind":"x","payload":"p2"}`, string(domain.MergeRewrite(raw(`{"kind":"y"}`), raw(`{"kind":"x","payload":"p2"}`))))
	assert.JSONEq(t, `"enc2"`, string(domain.MergeRewrite(raw(`"enc1"`), raw(`"enc2"`))))
	assert.JSONEq(t, `{"k":1,"$enc":"enc2"}`, string(domain.MergeRewrite(raw(`{"k":1,"$enc":"enc1"}`), raw(`"enc2"`))))
	assert.JSONEq(t, `{"k":1}`, string(domain.MergeRewrite(raw(`{"k":1}`), nil)))
}
