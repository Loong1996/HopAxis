package nodechannel

import (
	"errors"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Report only stable, bounded categories. Neither the outer proxy response
// nor a remote error string belongs in a progress hint.
type Failure struct {
	Stage string
	Err   error
}

func (e *Failure) Error() string { return e.Err.Error() }
func (e *Failure) Unwrap() error { return e.Err }

func Diagnostic(err error) string {
	var f *Failure
	if errors.As(err, &f) {
		return f.Stage
	}
	switch {
	case errors.Is(err, identity.ErrControllerPin):
		return "inner-pin"
	case errors.Is(err, identity.ErrControllerValidity):
		return "inner-validity"
	}
	return ""
}
