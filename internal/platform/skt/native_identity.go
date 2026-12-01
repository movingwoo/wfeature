package skt

import (
	"bytes"
	"encoding/hex"
	"fmt"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/wipic"
)

// A native package is a handset's installed directory, so what the title wrote
// there can identify that handset. The original readers compare this identity
// with the running handset. An explicit handset runs those checks unchanged.
// With the implicit handset, a registered code correction can accept the
// subscriber comparison while the guest verifies its other fields. Each
// correction is scoped to an exact executable digest and instruction window.
// See docs/skt-native.md#skt-native-identity.
type nativeIdentityFix struct {
	fix    string
	status backend.AuthenticationStatus
	// offset is where the compiled comparison sits in the code region, window
	// the bytes there that have to match exactly before anything is changed,
	// relax where in the window the replacement goes, and replacement what
	// goes there.
	offset      uint32
	window      string
	relax       uint32
	replacement string
}

var nativeIdentityFixes = []nativeIdentityFix{
	{
		// The last digits of the number a packaged save was written under,
		// compared with the handset's. The branch that keeps the rejection
		// becomes `mov r8, r8`.
		fix: compatibility.SKTNativeSaveIdentity, status: backend.AuthenticationSKTNativeSaveSubscriber,
		offset: 0x89018, window: "00 23 00 28 00 d1 01 23 1b 06 18 0e", relax: 4, replacement: "c0 46",
	},
	{
		// The `cert.c2s` subscriber comparison, which reports error 5001 on a
		// mismatch. The three fields are compared in a row — subscriber (5001),
		// a second field (5002) and a token (5003); only the subscriber branch
		// is made to continue (`beq` to the next field becomes `b`), so the
		// others still run.
		fix: compatibility.SKTNativeCertSubscriber, status: backend.AuthenticationSKTNativeCertificate,
		offset: 0x1774e, window: "00 28 06 d0 36 4b 52 46 13 60", relax: 2, replacement: "06 e0",
	},
	{
		// An ARM title's CERTIDATA record comparison, run at start-up: the
		// record is read out of the title's packaged container, its field is
		// compared with the handset's number through the misc string compare,
		// and a mismatch stops the title on a blank screen. The comparison's
		// `bne` to the rejection becomes a no-op, so the mismatch falls through
		// to the acceptance the match reaches; the record's presence and the
		// two checks ahead of this one still run.
		fix: compatibility.SKTNativeCertDataSubscriber, status: backend.AuthenticationSKTNativeCertificate,
		offset: 0x48134, window: "10 20 90 e5 0d 00 a0 e1 12 ff 2f e1 00 00 50 e3 03 00 00 1a 01 00 a0 e3", relax: 16, replacement: "00 00 a0 e1",
	},
}

// registeredFixes answers the fixes the registry selects for this executable's
// digest, in table order.
func (executable *NativeExecutable) registeredFixes() []nativeIdentityFix {
	if executable == nil {
		return nil
	}
	digest := hex.EncodeToString(executable.Digest[:])
	var selected []nativeIdentityFix
	for _, fix := range nativeIdentityFixes {
		if compatibility.HasFix("skt", compatibility.NativeModule, digest, fix.fix) {
			selected = append(selected, fix)
		}
	}
	return selected
}

// IdentityCompatibility reports the authentication status this executable's
// registered fixes carry, if any. A certificate adaptation outranks a save one
// in what the session reports, because reaching play is what the certificate
// gate decides.
func (executable *NativeExecutable) IdentityCompatibility() (backend.AuthenticationStatus, bool) {
	selected := executable.registeredFixes()
	if len(selected) == 0 {
		return "", false
	}
	return representativeStatus(selected), true
}

// ApplyIdentityCompatibility applies every fix the registry selects to code
// laid out by Load, and reports the representative status. It refuses, and
// changes nothing, when any selected fix's compiled window is not the one it
// was written for.
func (executable *NativeExecutable) ApplyIdentityCompatibility(code []byte) (backend.AuthenticationStatus, error) {
	if executable == nil {
		return "", fmt.Errorf("executable is not parsed")
	}
	selected := executable.registeredFixes()
	if len(selected) == 0 {
		return backend.AuthenticationUnsupported, nil
	}
	// Check every window before changing anything, so a refusal leaves the
	// code untouched rather than half-adapted.
	for _, fix := range selected {
		window := mustHex(fix.window)
		end := uint64(fix.offset) + uint64(len(window))
		if end > uint64(len(code)) || !bytes.Equal(code[fix.offset:end], window) {
			return "", fmt.Errorf("SKT native identity compatibility %s: the compiled comparison is not the recognized one", fix.fix)
		}
	}
	for _, fix := range selected {
		copy(code[fix.offset+fix.relax:], mustHex(fix.replacement))
	}
	return representativeStatus(selected), nil
}

// ApplyIdentityCompatibility selects the code and handset identity for a native
// session. When a handset is configured, its own number reaches every recognized
// save and certificate check in the original program.
func (archive *NativeArchive) ApplyIdentityCompatibility(code []byte, configuredNumber string) (backend.AuthenticationStatus, string, error) {
	if archive == nil || archive.Executable == nil {
		return "", "", fmt.Errorf("executable is not parsed")
	}
	executable := archive.Executable
	usesRecord := compatibility.HasFix("skt", compatibility.NativeModule, hex.EncodeToString(executable.Digest[:]), compatibility.SKTNativePackagedSubscriber)
	if configuredNumber != "" && (usesRecord || len(executable.registeredFixes()) != 0 || executable.readsPairedCertificate()) {
		return backend.AuthenticationGuestManaged, configuredNumber, nil
	}
	status, err := executable.ApplyIdentityCompatibility(code)
	if err != nil {
		return "", "", err
	}
	if paired := archive.PairedCertificateSubscriber(); paired != "" {
		return backend.AuthenticationSKTNativeCertificate, paired, nil
	}
	if usesRecord {
		if number := packagedSubscriber(archive.Files["mmm.sav"]); number != "" {
			return backend.AuthenticationSKTNativeSaveSubscriber, number, nil
		}
	}
	return status, "", nil
}

// The reader compares MIN with the NUL-padded string in the first 16
// bytes. Byte 16 is a separate guest field.
func packagedSubscriber(record []byte) string {
	if len(record) != 17 {
		return ""
	}
	digits, padding, ok := bytes.Cut(record[:16], []byte{0})
	if !ok || len(bytes.Trim(padding, "\x00")) != 0 || wipic.ValidateSubscriberNumber(string(digits)) != nil {
		return ""
	}
	return string(digits)
}

// representativeStatus picks the one status the session reports for a set of
// applied fixes: a certificate adaptation if any, otherwise the first.
func representativeStatus(selected []nativeIdentityFix) backend.AuthenticationStatus {
	for _, fix := range selected {
		if fix.status == backend.AuthenticationSKTNativeCertificate {
			return fix.status
		}
	}
	return selected[0].status
}

// DiscardsOwnerState reports whether the registry recognizes this executable
// as a device dump whose previous owner's install-directory state should be
// withheld, so the game starts fresh rather than loading another handset's
// device-bound saves. See ProgramFiles.
func (executable *NativeExecutable) DiscardsOwnerState() bool {
	if executable == nil {
		return false
	}
	digest := hex.EncodeToString(executable.Digest[:])
	return compatibility.HasFix("skt", compatibility.NativeModule, digest, compatibility.SKTNativeDiscardOwnerState)
}

// NativeHeavyLoadAllowance is the Host service step allowance a title the
// registry marks with skt.native_service_allowance is given, in place of the
// engine's default. One local title's first stage load — its own bit-serial
// decryption of its tables — takes about
// 1.26 billion ARM steps in a single timer callback that neither returns to the
// Host nor polls the clock, past the default ceiling that stops a runaway. This
// is a ceiling for that one load, not a figure it approaches every call.
const NativeHeavyLoadAllowance = 2_000_000_000

// ServiceAllowance reports the Host service step allowance this executable is to
// run under, or zero for the engine's default. The registry raises it for a
// title whose own one-shot load legitimately runs past the default ceiling; the
// default still bounds every other title, so one title's heavy load does not
// weaken what stops a real runaway. See docs/skt-native.md.
func (executable *NativeExecutable) ServiceAllowance() uint64 {
	if executable == nil {
		return 0
	}
	digest := hex.EncodeToString(executable.Digest[:])
	if compatibility.HasFix("skt", compatibility.NativeModule, digest, compatibility.SKTNativeServiceAllowance) {
		return NativeHeavyLoadAllowance
	}
	return 0
}

func mustHex(text string) []byte {
	data, err := hex.DecodeString(string(bytes.ReplaceAll([]byte(text), []byte(" "), nil)))
	if err != nil {
		panic(err)
	}
	return data
}
