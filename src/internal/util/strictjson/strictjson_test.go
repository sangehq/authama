package strictjson

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestExplainNamesTheFieldAndTheUpdate(t *testing.T) {
	var v struct {
		Known int `json:"known"`
	}
	dec := json.NewDecoder(strings.NewReader(`{"added_later":1}`))
	dec.DisallowUnknownFields()
	err := dec.Decode(&v)
	got := Explain(err)
	// The first part is encoding/json's own wording: this fails if it changes.
	for _, want := range []string{`unknown field "added_later"`, "typo", "newer authama", UpdateURL} {
		if got == nil || !strings.Contains(got.Error(), want) {
			t.Errorf("Explain(%v) = %v, want it to say %q", err, got, want)
		}
	}
	if !errors.Is(got, err) {
		t.Error("the decoder's error is not wrapped")
	}
}

func TestExplainLeavesOtherErrorsAlone(t *testing.T) {
	for _, err := range []error{nil, errors.New("unexpected end of JSON input"), fmt.Errorf("alias %q is taken", "a")} {
		if got := Explain(err); got != err {
			t.Errorf("Explain(%v) = %v", err, got)
		}
	}
}
