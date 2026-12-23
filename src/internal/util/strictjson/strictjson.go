// Package strictjson explains the errors of authama's strict JSON readers,
// which refuse a field they do not know rather than drop it.
package strictjson

import (
	"fmt"
	"strings"
)

// UpdateURL is where the newest authama is downloaded from.
const UpdateURL = "https://github.com/sangehq/authama/releases"

// UpdateHint says how to go on when a newer authama wrote the file.
const UpdateHint = "update authama on this machine: " + UpdateURL

// Explain adds to an unknown-field error what it usually means: a typo in a
// file edited by hand, or a file from a newer authama. Any other error, nil
// included, is returned as it is. encoding/json has no type for this error,
// so its text is all there is to go by; a test holds that text.
func Explain(err error) error {
	if err == nil || !strings.HasPrefix(err.Error(), "json: unknown field ") {
		return err
	}
	return fmt.Errorf("%w: a typo, or a newer authama wrote this file (%s)", err, UpdateHint)
}
