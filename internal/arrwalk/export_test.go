package arrwalk

import "errors"

// WalkErrArr returns the arr identity (ArrSonarr or ArrRadarr) a Walk error
// carries for its failed side, or "" for an error that names no side (Walk's
// final cancellation guard, or any non-walk error).
func WalkErrArr(err error) string {
	if side, ok := errors.AsType[*walkSideError](err); ok {
		return side.arr
	}
	return ""
}
