// Package lockrelease marks the failure to release a lock an application operation
// owned, so the command can report it beside the operation's own outcome instead of
// discarding it in deferred cleanup.
//
// A release failure is not the operation's failure. Whatever the operation published,
// removed or changed before its locks were released stays done; the caller reports
// that result with the release failure, and classifies an operation's own error by
// that error alone — a release failure's cause never decides the command's exit.
package lockrelease

import (
	"errors"
	"reflect"
)

// Error is a failed release of an owned lock. Its cause is kept for the diagnostic.
type Error struct{ err error }

func (e *Error) Error() string { return "releasing a lock this command held failed: " + e.err.Error() }

// Unwrap returns the release's own error.
func (e *Error) Unwrap() error { return e.err }

// Join adds release's failure to err, the operation's own error or nil. A nil
// release error leaves err unchanged.
func Join(err, release error) error {
	if release == nil {
		return err
	}
	return errors.Join(err, &Error{err: release})
}

// Split separates err into the release failures Join added to it, in the order they
// were joined, and the operation's own failure, nil when there is none.
func Split(err error) (released []error, primary error) {
	var own []error
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		if r, ok := e.(*Error); ok {
			released = append(released, r)
			return
		}
		if j, ok := e.(interface{ Unwrap() []error }); ok && isJoin(e) {
			for _, c := range j.Unwrap() {
				walk(c)
			}
			return
		}
		own = append(own, e)
	}
	walk(err)
	if len(released) == 0 {
		return nil, err
	}
	switch len(own) {
	case 0:
		return released, nil
	case 1:
		return released, own[0]
	default:
		return released, errors.Join(own...)
	}
}

// joinType is the type errors.Join builds. Split descends only into those values:
// another multi-error is an operation's own error and is kept whole.
var joinType = reflect.TypeOf(errors.Join(errors.New("")))

func isJoin(e error) bool { return reflect.TypeOf(e) == joinType }
