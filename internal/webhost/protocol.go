package webhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
)

// The session protocol. The page and the server exchange JSON in text frames
// and frame images in binary ones, which is the whole reason for the split:
// a picture is bytes and everything else is a handful of fields, and neither
// should pay for the other's encoding.
//
// It is deliberately small. The page does not describe how to run a game, it
// says which game and which key; everything about how a game is run stays on
// the side that is running it.

// clientMessage is anything the page sends. Only Kind is always present; the
// rest is read according to it.
type clientMessage struct {
	Kind  string `json:"kind"`
	Epoch uint64 `json:"epoch,omitempty"`

	// Game is the archive path from games.json, for kind "start".
	Game string `json:"game,omitempty"`
	// QuickLoad starts from the persistent checkpoint instead of guest startup.
	QuickLoad bool `json:"quick_load,omitempty"`
	// LegacyAuthentication is accepted from older pages and ignored. New starts
	// always select recognized compatibility; the browser has no policy switch.
	LegacyAuthentication bool `json:"authentication,omitempty"`

	// Action and Code carry one key event: "press" or "release", and the
	// MIDP-style code the keypad has always sent. A page may still send
	// "repeat" — the operating system's repeat of a held keyboard key — and
	// the session drops it: the repeat a title gets is the handset's, made on
	// the session's clock. See `docs/history/session.md`, "A held key repeats
	// on the handset's clock".
	Action string `json:"action,omitempty"`
	Code   int32  `json:"code,omitempty"`

	// X and Y carry one touch, for kind "pointer", in the guest's own screen
	// coordinates. The page undoes its own magnification and letterboxing
	// before it sends one, because only the page knows what it put between
	// the finger and the game — the server would have to be told the canvas
	// geometry every frame to work it out, and it is the page's geometry.
	//
	// Action is the same field a key uses and carries "press", "drag" or
	// "release". A touch on the top-left pixel sends no coordinate at all,
	// which decodes to the zero it meant — this struct is only ever decoded
	// on the way in.
	X int32 `json:"x,omitempty"`
	Y int32 `json:"y,omitempty"`

	// Value carries the single number of the settings messages: the speed
	// multiplier for "speed" and the magnification for "scale".
	Value float64 `json:"value,omitempty"`

	// Width and Height are the handset screen a "start" asks for. They are
	// optional, and when they are absent the archive decides: a KTF title
	// starts on the handset its descriptor declares and an SKT title on the
	// one its resource names say, and anything that says nothing on 240x320
	// — see session.Options. A title packaged for a smaller phone reads its
	// screen and then loads artwork by that size, so the one that ships no
	// 240-wide set cannot be run on a 240-wide screen at all — see
	// docs/skvm.md. Every platform honours a size that is sent; the started
	// message reports the screen the game actually got, which is what the
	// page reads back, and the one a start without a size would take.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`

	// The cheat fields, for kind "cheat". Op names the panel's operation, and
	// the rest are its arguments. Command is a line of the text console, which
	// only a test server answers (see Server.textConsole).
	Op      string `json:"op,omitempty"`
	Command string `json:"command,omitempty"`
	Type    string `json:"type,omitempty"`
	Filter  string `json:"filter,omitempty"`
	Operand int64  `json:"operand,omitempty"`
	Address uint32 `json:"address,omitempty"`
	All     bool   `json:"all,omitempty"`
	Table   string `json:"table,omitempty"`

	// Label names a stored debug report, for kind "report".
	Label string `json:"label,omitempty"`

	// Token is the browser capability, shared by its tabs. Start may supply it;
	// legacy clients omit it and receive a random one in started. Resume uses
	// it to find the current game, with Takeover only on explicit user action.
	Token        string `json:"token,omitempty"`
	Takeover     bool   `json:"takeover,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`

	// ID lets a page match an answer to the request that asked for it. Zero
	// means the page is not waiting for one.
	ID uint64 `json:"id,omitempty"`

	// Text and Edit identify a native-keyboard edit, separate from key events.
	Text string `json:"text,omitempty"`
	Edit uint64 `json:"edit,omitempty"`
}

// Message kinds the page may send.
const (
	clientStart       = "start"
	clientResume      = "resume"
	clientPark        = "park"
	clientPing        = "ping"
	clientAudioResume = "audioResume"
	clientKey         = "key"
	clientPointer     = "pointer"
	clientText        = "text"
	clientSpeed       = "speed"
	clientScale       = "scale"
	clientCheat       = "cheat"
	clientReport      = "report"
	clientStop        = "stop"
	clientQuickSave   = "quickSave"
	clientQuickLoad   = "quickLoad"
)

// serverMessage is anything the server sends in a text frame. A picture
// travels as a binary frame instead — a bare PNG in the first protocol, a
// sixteen-byte header and a PNG in the second — and so does the second
// protocol's sound; see frame_patch.go and audio_stream.go.
type serverMessage struct {
	Kind  string `json:"kind"`
	Epoch uint64 `json:"epoch,omitempty"`

	// ID echoes the request this answers, when it answers one.
	ID uint64 `json:"id,omitempty"`

	// Message carries an error's text or a human-readable answer.
	Message string `json:"message,omitempty"`

	// Exited marks an "error" that is a game ending rather than a failure.
	//
	// It rides on the error kind rather than getting one of its own because
	// the page settles a request on its id, and only the error kind settles a
	// request that produced no game — a start that ends this way has nothing
	// to hand back and must still answer the request that asked for it. The
	// page reads this to say "the game closed itself" instead of showing the
	// platform's own text as a fault.
	Exited bool `json:"exited,omitempty"`

	// Profile is this server's build profile, sent once with "ready". The page
	// shows the developer's half of its interface — the run log and the report
	// button — only when a debug build answers, so a release is the same page
	// without the parts that only mean something to whoever is debugging it.
	Profile string `json:"profile,omitempty"`

	// Started describes the game that is now running.
	Started *startedMessage `json:"started,omitempty"`

	// Audio is a batch of sound events in the order the guest played them.
	Audio []audioEvent `json:"audio,omitempty"`

	// Stats is what the session is costing, for the page's status line.
	Stats *statsMessage `json:"stats,omitempty"`

	// Cheat answers a cheat operation. Only the fields the operation produces
	// are present, so a scan carries candidates and a freeze carries the
	// freeze list.
	Cheat *cheatResult `json:"cheat,omitempty"`

	// Vibrate is one vibration the guest asked for. It is sent when the guest
	// makes a request rather than every tick: the core reports a request that
	// stands until the next one, and re-sending it sixty times a second would
	// make a single buzz into a stutter.
	Vibrate *vibrateMessage `json:"vibrate,omitempty"`

	// Resumed answers a "resume": false says there was no game under that
	// token, which is the ordinary answer after a server restart rather than a
	// failure. A true answer arrives as "started" instead, because a page that
	// has its game back needs everything a page that just started one does.
	Resumed      bool              `json:"resumed,omitempty"`
	Occupied     bool              `json:"occupied,omitempty"`
	Confirmation string            `json:"confirmation,omitempty"`
	TextInput    *textInputMessage `json:"textInput,omitempty"`
}

type textInputMessage struct {
	Edit      uint64 `json:"edit"`
	Text      string `json:"text"`
	MaxLength int    `json:"maxLength"`
	Multiline bool   `json:"multiline"`
	Password  bool   `json:"password"`
	Append    bool   `json:"append,omitempty"`
	InputMode string `json:"inputMode"`
}

// cheatResult is the union of what the cheat operations answer. The panel that
// asked knows which field it wants; sending one shape keeps the protocol from
// needing a message kind per operation.
// Nothing here is omitempty. Zero is an answer: a reset says "no candidates",
// releasing the last freeze says "nothing is held", and a scan that narrows to
// nothing says so too. Leaving those out of the JSON turns the answer into an
// absent field, and the panel then renders `undefined` instead of zero — which
// is how a working reset looked like a broken one.
type cheatResult struct {
	Count      int                    `json:"count"`
	Items      []cheat.PanelCandidate `json:"items"`
	Frozen     []cheat.PanelFreeze    `json:"frozen"`
	Watches    []uint32               `json:"watches"`
	Hits       *cheat.PanelHits       `json:"hits,omitempty"`
	Applied    int                    `json:"applied"`
	Table      string                 `json:"table,omitempty"`
	Searchable bool                   `json:"searchable"`
}

// empty answers the fields a nil slice would otherwise marshal as `null`. A
// panel iterating the answer has to find a list there, empty or not.
func (result *cheatResult) normalize() *cheatResult {
	if result.Items == nil {
		result.Items = []cheat.PanelCandidate{}
	}
	if result.Frozen == nil {
		result.Frozen = []cheat.PanelFreeze{}
	}
	if result.Watches == nil {
		result.Watches = []uint32{}
	}
	return result
}

// Message kinds the server may send.
const (
	serverReady    = "ready"
	serverStarted  = "started"
	serverExited   = "exited"
	serverError    = "error"
	serverAudio    = "audio"
	serverStats    = "stats"
	serverResult   = "result"
	serverResumed  = "resumed"
	serverDetached = "detached"
	serverVibrate  = "vibrate"
	serverRestored = "restored"
)

// vibrateMessage is one request of the handset's motor.
//
// The level is the guest's own 0..100 scale and travels unchanged, even though
// the browser's `navigator.vibrate` has no strength at all: what a Host does
// with a request is the Host's business, and an Android build has an amplitude
// to give it. Throwing the number away here would make it unrecoverable there.
//
// A duration of zero with a level above zero means the guest wants the motor
// running until it says otherwise; the page reads that rather than being sent
// a made-up length. A level of zero is the guest turning it off.
type vibrateMessage struct {
	Level        int `json:"level"`
	Milliseconds int `json:"ms"`
}

type startedMessage struct {
	Authentication backend.AuthenticationStatus `json:"authentication"`
	Game           string                       `json:"game,omitempty"`
	ArchiveID      string                       `json:"archive_id,omitempty"`
	Platform       string                       `json:"platform"`
	AID            string                       `json:"aid,omitempty"`
	PID            string                       `json:"pid,omitempty"`
	Name           string                       `json:"name,omitempty"`
	SaveOwner      string                       `json:"save_owner,omitempty"`
	MainClass      string                       `json:"main_class,omitempty"`
	// Width and Height are the picture's size before magnification, so the
	// page can lay out before the first frame arrives.
	Width  int `json:"width"`
	Height int `json:"height"`
	// AutoWidth and AutoHeight are the screen a start that sends no size
	// takes for this game, which is what the page's automatic choice means.
	// The page cannot read the archive, and it is told on every start, load
	// and return rather than learning it from a start that happened to send
	// nothing: what decides whether a change in its menu needs a restart is
	// this against the screen the game is on, never what the menu said.
	AutoWidth  int `json:"auto_width"`
	AutoHeight int `json:"auto_height"`
	// Token names this game if its page has to come back to it. The page keeps
	// it for as long as the game runs and sends it with "resume" after a
	// dropped connection; see resume.go for what it is worth and for how long.
	Token string `json:"token,omitempty"`
	// CanWatch says the platform can report what wrote an address. It is a
	// property of the platform rather than of the game, and the page needs it
	// before it offers the control: a panel that polls for write hits on a
	// platform that cannot record them gets an error every interval, and the
	// refresh that shares the poll never runs.
	CanWatch bool `json:"can_watch"`
	// CanTouch says a touch on the canvas would reach the game. Like CanWatch
	// it is a property of the platform rather than of the game, and the page
	// asks before it starts sending: a canvas that forwards every thumb to a
	// game that cannot take one is a stream of messages nothing reads.
	CanTouch      bool `json:"can_touch"`
	CanCheckpoint bool `json:"can_checkpoint"`
	HasCheckpoint bool `json:"has_checkpoint"`
	// Restored tells the page to keep the saved speed instead of overwriting
	// it with a preference for new starts.
	Restored bool    `json:"restored,omitempty"`
	Speed    float64 `json:"speed,omitempty"`
}

// statsMessage is how the page knows whether the server is keeping up. It is
// the server's side of the tick-cost report the browser build collects for
// itself: on this path the emulator is not in the page, so the page cannot
// measure it.
type statsMessage struct {
	// Fps is frames actually sent over the last window.
	Fps float64 `json:"fps"`
	// Skipped counts frames the game finished that were dropped rather than
	// sent, because the connection was still busy with the previous one.
	Skipped uint64 `json:"skipped"`
	// TickMillis is the average cost of one tick on the server.
	TickMillis float64 `json:"tick_ms"`
	// FrameBytes is the average encoded size of a sent frame.
	FrameBytes int `json:"frame_bytes"`
	// TickRate is how many times a second the emulator went round. It is what
	// separates a session that is short of processor from one that is stuck:
	// the first turns as fast as it can and spends every tick working, and
	// nothing but this says which of those the tick cost adds up to.
	TickRate float64 `json:"tick_rate"`
	// Speed is guest time over real time. One is the pace the game was written
	// for and below one is the server falling short of it — 0.75 is a game
	// playing a quarter slower than it should. Above one is a guest whose own
	// work outran its timer schedule, which a world load does every time and
	// which is not a fault. It is zero when the platform has no clock of its
	// own to compare.
	Speed float64 `json:"speed"`
	// Shed counts messages — audio, statistics — thrown away because the
	// connection was behind rather than the server. Frames dropped for the
	// same reason are counted by Skipped.
	Shed uint64 `json:"shed"`
	// BytesPerSecond is everything written to the socket over the window —
	// pictures, sound and text, with their WebSocket framing — which is what
	// a metered link pays for, less the transport's own headers.
	BytesPerSecond float64 `json:"bytes_per_second"`
}

// audioEvent is one call the guest made on the audio sink. The names match the
// methods the page's synthesiser exposes, so sound is a matter of forwarding
// the guest's calls rather than shipping samples: the events arrive over the
// socket and are played in the page.
type audioEvent struct {
	Kind       string   `json:"kind"`
	At         *float64 `json:"at,omitempty"` // Presentation seconds; nil preserves legacy arrival scheduling.
	Sound      uint32   `json:"sound,omitempty"`
	Channel    uint8    `json:"channel,omitempty"`
	PCMChannel uint16   `json:"pcmChannel,omitempty"`
	Note       uint8    `json:"note,omitempty"`
	Velocity   uint8    `json:"velocity,omitempty"`
	Program    uint8    `json:"program,omitempty"`
	Control    uint8    `json:"control,omitempty"`
	Value      uint16   `json:"value,omitempty"`
	Age        uint32   `json:"age,omitempty"` // Elapsed note envelope time in milliseconds.
	// Voice is the slot of one of the sound's own FM voices: the one a
	// voice event defines, or the one a note plays at Pitch.
	Voice uint8 `json:"voice,omitempty"`
	Pitch uint8 `json:"pitch,omitempty"`

	// Channels, Rate and Samples describe a sampled sound. Samples are
	// base64-encoded signed 16-bit little-endian frames rather than a JSON
	// array of numbers: a one-second sound is tens of thousands of samples,
	// and as text that is an order of magnitude more bytes than the sound.
	Channels   uint8  `json:"channels,omitempty"`
	Rate       uint32 `json:"rate,omitempty"`
	Samples    string `json:"samples,omitempty"`
	FramePhase uint32 `json:"framePhase,omitempty"` // Billionths of the first remaining PCM frame.

	// Data carries a SysEx message, base64-encoded for the same reason.
	Data string `json:"data,omitempty"`

	// midiNote is the kit key for a page that declines the file's voices.
	midiNote uint8

	// pcm and raw are the sample and SysEx bytes the collector copied from
	// the guest. Each protocol encodes them its own way when the batch is
	// sent: base64 into the fields above, or once each in binary.
	pcm []byte
	raw []byte
}

// Audio event kinds.
const (
	audioClock         = "clock"
	audioNoteOn        = "noteOn"
	audioNoteResume    = "noteResume"
	audioNoteOff       = "noteOff"
	audioProgramChange = "programChange"
	audioControlChange = "controlChange"
	audioPCMControl    = "pcmControl"
	audioPitchBend     = "pitchBend"
	audioSysEx         = "sysex"
	audioPlayWave      = "playWave"
	audioStopSound     = "stopSound"
	audioSoundGain     = "soundGain"
	audioVoice         = "voice"
	// audioAllOff has no counterpart in the guest's sink: it is what the
	// server says when a game ends, because a note that was sounding at that
	// moment has no one left to release it.
	audioAllOff = "allOff"
)

func encodeMessage(message serverMessage) ([]byte, error) {
	encoded, err := json.Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("webhost: encode %s message: %w", message.Kind, err)
	}
	return encoded, nil
}

// decodeClientMessage reads one message from the page. It is strict about the
// envelope and forgiving about nothing: everything here arrives from a browser
// tab that may not be the one that was meant to be there.
func decodeClientMessage(text string, message *clientMessage) error {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(message); err != nil {
		return fmt.Errorf("message is not a session command: %v", err)
	}
	if message.Kind == "" {
		return errors.New("message has no kind")
	}
	return nil
}
