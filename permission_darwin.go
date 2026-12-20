//go:build darwin && !ios

package mic

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// macOS gives a process without microphone access silence, not an error, so
// the backend asks AVFoundation for the access state itself: refused access
// fails Open, and a prompt still open when Open returns is checked again by
// Err until it is answered.

// AVAuthorizationStatus.
const (
	authNotDetermined = 0
	authRestricted    = 1 // parental controls or an MDM profile
	authDenied        = 2
	authAuthorized    = 3
)

// authRecheck spaces Err's checks while the prompt is open: Err may be
// polled every frame, and each check is an Objective-C message send.
const authRecheck = 250 * time.Millisecond

var (
	authOnce sync.Once
	authFn   func() int

	// authorization reports the microphone access state, or ok false when
	// AVFoundation can't say, and the backend then carries on as before.
	// A variable so tests can stand in for TCC.
	authorization = avAuthorization
)

func avAuthorization() (status int, ok bool) {
	authOnce.Do(func() {
		avf, err := purego.Dlopen("/System/Library/Frameworks/AVFoundation.framework/AVFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		// AVMediaTypeAudio is an exported NSString *, so the symbol is the
		// variable's address. Reading through &sym keeps vet's unsafe.Pointer
		// rule (no uintptr-to-pointer conversion of a computed value).
		sym, err := purego.Dlsym(avf, "AVMediaTypeAudio")
		if err != nil || sym == 0 {
			return
		}
		mediaType := **(**objc.ID)(unsafe.Pointer(&sym))
		cls := objc.ID(objc.GetClass("AVCaptureDevice"))
		if mediaType == 0 || cls == 0 {
			return
		}
		sel := objc.RegisterName("authorizationStatusForMediaType:")
		authFn = func() int { return int(cls.Send(sel, mediaType)) }
	})
	if authFn == nil {
		return 0, false
	}
	return authFn(), true
}

func refused(status int) bool { return status == authDenied || status == authRestricted }

// errRefused says where on macOS access is granted.
var errRefused = fmt.Errorf("%w (System Settings > Privacy & Security > Microphone, for the app that launched this program)", ErrPermissionDenied)

// permissionCheck is what Open does about access: an error when it was
// refused, and otherwise, while the prompt is open, a check for Err.
func permissionCheck() (error, func() (error, bool)) {
	status, ok := authorization()
	if !ok || status == authAuthorized {
		return nil, nil
	}
	if refused(status) {
		return errRefused, nil
	}
	var last time.Time
	return nil, func() (error, bool) {
		if time.Since(last) < authRecheck {
			return nil, false
		}
		last = time.Now()
		status, ok := authorization()
		switch {
		case !ok || status == authAuthorized:
			return nil, true
		case refused(status):
			return errRefused, true
		}
		return nil, false
	}
}
