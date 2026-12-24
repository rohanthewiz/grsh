// Changed for grsh: see internal/readline/README.md.

package core

import (
	"errors"
	"io"
	"os"
	"regexp"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/rivo/uniseg"

	"github.com/rohanthewiz/grsh/internal/readline/inputrc"
	"github.com/rohanthewiz/grsh/internal/readline/internal/strutil"
)

const (
	keyScanBufSize = 1024
)

// Stdin is used by the Keys struct to read and write keys.
// It can be overwritten to use other file descriptors or
// custom io.Readers, such as the one used on Windows.
var Stdin io.ReadCloser = os.Stdin

var rxRcvCursorPos = regexp.MustCompile(`\x1b\[([0-9]+);([0-9]+)R`)

// errInputWake is returned by the input read when it was interrupted by an
// async refresh request (RequestRefresh) rather than by actual key input.
var errInputWake = errors.New("readline: input wake")

// Keys is used to read, manage and use keys input by the shell user.
type Keys struct {
	buf       []byte       // Keys read and waiting to be used.
	matched   []rune       // Keys that have been successfully matched against a bind.
	macroKeys []rune       // Keys that have been fed by a macro.
	mustWait  bool         // Keys are in the stack, but we must still read stdin.
	waiting   bool         // Currently waiting for keys on stdin.
	reading   bool         // Currently reading keys out of the main loop.
	keysOnce  chan []byte  // Passing keys from the main routine.
	cursor    chan []byte  // Cursor coordinates has been read on stdin.
	cursorDue atomic.Int32 // Probes waiting for a cursor answer (see cursorAnswer).
	resize    chan bool    //nolint:unused // Resize events on Windows are sent on stdin; consumed only by the windows build.

	wakeMu    sync.Mutex // Guards the wake fields against RequestRefresh (other goroutine).
	wakeR     int        // Read end of the async-refresh wake pipe.
	wakeW     int        // Write end of the async-refresh wake pipe.
	wakeReady bool       // Whether the wake pipe is initialized and usable.

	eof     bool            // EOF has been reached.
	readErr error           // First non-EOF, non-wake input failure (e.g. a revoked tty).
	cfg     *inputrc.Config // Configuration file used for meta key settings
	mutex   sync.RWMutex    // Concurrency safety
}

// WaitAvailableKeys waits until an input key is either read from standard input,
// or directly returns if the key stack still/already has available keys.
func WaitAvailableKeys(keys *Keys, cfg *inputrc.Config) {
	keys.cfg = cfg

	if len(keys.buf) > 0 && !keys.mustWait {
		return
	}

	// The macro engine might have fed some keys
	if len(keys.macroKeys) > 0 {
		return
	}

	keys.mutex.Lock()
	keys.waiting = true
	keys.cursor = make(chan []byte)
	keys.mutex.Unlock()

	defer func() {
		keys.mutex.Lock()
		keys.waiting = false
		keys.mutex.Unlock()
	}()

	for {
		// Start reading from os.Stdin in the background.
		// We will either read keyBuf from user, or an EOF
		// send by ourselves, because we pause reading.
		keyBuf, err := keys.readInputFiltered()
		if err != nil {
			// Wake: an async refresh was requested (RequestRefresh) — return
			// with no keys so the main loop repaints the (possibly updated) UI
			// and waits again. EOF: input stream closed. Any other error (e.g.
			// a revoked tty) is a real read failure: record it so the main loop
			// can surface it and exit, instead of spinning on it forever.
			switch {
			case errors.Is(err, errInputWake):
			case errors.Is(err, io.EOF):
				keys.mutex.Lock()
				keys.eof = true
				keys.mutex.Unlock()
			default:
				keys.mutex.Lock()
				if keys.readErr == nil {
					keys.readErr = err
				}
				keys.mutex.Unlock()
			}

			return
		}

		if len(keyBuf) == 0 {
			continue
		}

		switch {
		case keys.reading:
			keys.keysOnce <- keyBuf
			continue

		default:
			keys.store(keyBuf)
		}

		return
	}
}

// Empty reports whether there are no keys available to dispatch: neither
// buffered input keys nor macro-fed keys. The main loop uses this to detect a
// bare async-refresh wake (which returns from WaitAvailableKeys with no keys).
func (k *Keys) Empty() bool {
	k.mutex.RLock()
	defer k.mutex.RUnlock()

	return len(k.buf) == 0 && len(k.macroKeys) == 0
}

// IsEOF returns true if the input stream has reached the end.
func (k *Keys) IsEOF() bool {
	k.mutex.RLock()
	defer k.mutex.RUnlock()

	return k.eof
}

// ReadError returns the first non-EOF input failure observed while reading keys
// (for instance a revoked tty), or nil. Async-refresh wakes are not errors and
// are never reported here. The main loop uses this to exit cleanly instead of
// spinning on an unrecoverable input stream.
func (k *Keys) ReadError() error {
	k.mutex.RLock()
	defer k.mutex.RUnlock()

	return k.readErr
}

// The keys of a macro come before the typed keys in the stack (N-093). A
// macro runs when the key that calls it is dispatched, so the keys behind that
// one were typed after it: Ctrl+X m z, with Ctrl+X m bound to "hello", is
// "helloz". The two queues used to be read typed first, which made it
// "zhello". Every function that takes a key from the stack reads them in this
// order, and MatchedKeys puts keys back in it. Feed puts a macro in front of
// the macro keys left, so a macro run by another one goes before the rest of
// that one, as in GNU readline.

// PeekKey returns the first key in the stack, without removing it.
func PeekKey(keys *Keys) (key byte, empty bool) {
	switch {
	case len(keys.macroKeys) > 0:
		key = byte(keys.macroKeys[0]) //nolint:gosec // G115: byte-keyed API; macro keys are control bytes, truncation is intentional.
	case len(keys.buf) > 0:
		key = keys.buf[0]
	default:
		return byte(0), true
	}

	return key, false
}

// PopKey is used to pop a key off the key stack without
// yet marking this key as having matched a bind command.
func PopKey(keys *Keys) (key byte, empty bool) {
	switch {
	case len(keys.macroKeys) > 0:
		key = byte(keys.macroKeys[0]) //nolint:gosec // G115: byte-keyed API; macro keys are control bytes, truncation is intentional.
		keys.macroKeys = keys.macroKeys[1:]
	case len(keys.buf) > 0:
		key = keys.buf[0]
		keys.buf = keys.buf[1:]
	default:
		return byte(0), true
	}

	return key, false
}

// PeekChar returns the first character in the stack, without
// removing it (in order to provide Unicode support).
func PeekChar(keys *Keys) (char []byte, empty bool) {
	switch {
	case len(keys.macroKeys) > 0:
		// Macros already store keys as runes, just pick one.
		// Maybe long-term we should find a remedy to this: storing
		// macro keys as runes is inconsistent with the rest of our code.
		return []byte(string(keys.macroKeys[0])), false

	case len(keys.buf) > 0:
		// Use the uniseg library to correctly determine where each characters stop.
		char, _, _, _ = uniseg.FirstGraphemeCluster(keys.buf, -1)
		return char, false

	default:
		return nil, true
	}
}

// PopChar is used to pop a character off the key stack without
// yet marking this key as having matched a bind command.
func PopChar(keys *Keys) (char []byte, empty bool) {
	switch {
	case len(keys.macroKeys) > 0:
		char = []byte(string(keys.macroKeys[0]))
		keys.macroKeys = keys.macroKeys[1:]
	case len(keys.buf) > 0:
		char, keys.buf, _, _ = uniseg.FirstGraphemeCluster(keys.buf, -1)
	default:
		return nil, true
	}

	return char, false
}

// MatchedKeys is used to indicate how many keys have been evaluated against the shell
// commands in the dispatching process (regardless of if a command was matched or not).
// This function should normally not be used by external users of the library.
func MatchedKeys(keys *Keys, matched []byte, args ...byte) {
	if len(matched) > 0 {
		keys.matched = []rune(string(matched))
	}

	if len(args) > 0 {
		keys.putBack(args)
	}

	keys.mustWait = false
}

// putBack returns keys that were taken from the stack, and not used, to the
// front of it, ahead of every key that came behind them.
//
// Keys are taken macro keys first, then typed ones. So while macro keys are
// left, all those taken were macro keys, and they go back in front of those
// left. Once the macro keys are used up, those taken may be the end of a
// macro and then typed keys, in that order, and they go back in front of the
// typed keys. Either way the order they were taken in is kept:
//
//	macro  [a b c]  typed [x]    take a, b      put back: macro [a b c] typed [x]
//	macro  [a]      typed [x y]  take a, x      put back: macro []      typed [a x y]
func (k *Keys) putBack(keys []byte) {
	if len(k.macroKeys) == 0 {
		k.buf = append(append([]byte{}, keys...), k.buf...)
		return
	}

	// Macro keys are runes, and these were read as bytes: one byte per key,
	// or the bytes of one character (PeekChar). Decode what is valid UTF-8,
	// and take any other byte as the key it was read as.
	runes := make([]rune, 0, len(keys))

	for len(keys) > 0 {
		r, size := utf8.DecodeRune(keys)
		if r == utf8.RuneError && size <= 1 {
			r, size = rune(keys[0]), 1
		}

		runes = append(runes, r)
		keys = keys[size:]
	}

	k.macroKeys = append(runes, k.macroKeys...)
}

// MatchedPrefix is similar to MatchedKeys, except that the provided keys
// should not be flushed, since they only matched some binds by prefix and
// that we need more keys for an exact match (or failure).
func MatchedPrefix(keys *Keys, prefix ...byte) {
	if len(prefix) == 0 {
		return
	}

	keys.mutex.Lock()
	defer keys.mutex.Unlock()

	// Our keys are still considered unread, but they have been:
	// if there is no more keys in the stack, the next blocking
	// call to WaitAvailableKeys() should block for new keys.
	keys.mustWait = len(keys.buf) == 0
	keys.buf = append(prefix, keys.buf...)
	keys.matched = []rune(string(prefix))
}

// PopForce is used to force-remove a key from the buffer, without marking
// it as having matched a bind command. This is used, for example, when the
// escape has been handled specially as a Vim escape.
func PopForce(keys *Keys) (key byte, empty bool) {
	switch {
	case len(keys.macroKeys) > 0:
		key = byte(keys.macroKeys[0]) //nolint:gosec // G115: byte-keyed API; macro keys are control bytes, truncation is intentional.
		keys.macroKeys = keys.macroKeys[1:]
	case len(keys.buf) > 0:
		key = keys.buf[0]
		keys.buf = keys.buf[1:]
	default:
		return byte(0), true
	}

	// Force the macro recorder to use the matched keys.
	keys.mustWait = false

	return key, false
}

// MacroKeys returns the keys that have matched a given command, and thus can be recorded
// as a part of the current macro. This function is different from keys.Caller() in that it
// won't return keys that have only matched a prefix, to avoid recording them twice.
func MacroKeys(keys *Keys) []rune {
	if keys.mustWait {
		return nil
	}

	return keys.matched
}

// FlushUsed drops the keys that have matched a given command.
func FlushUsed(keys *Keys) {
	keys.mutex.Lock()
	keys.matched = nil
	defer keys.mutex.Unlock()
}

// ReadKey returns the next key, for a command that takes one as its argument
// (like Vim's f, t and r), along with whether this key is an escape/abort one.
// Any key behind it stays in the stack, to be dispatched after the command.
//
// The escape that starts an arrow or function key aborts the command too, but
// is not used up. Taking only the escape would leave the rest of the sequence
// to run as commands, so all of it stays, and does what it does at the prompt:
//
//	f, then ESC            the find is canceled
//	f, then ESC d d        the find is canceled, and dd deletes the line
//	f, then ESC [ A        the find is canceled, and Up goes back in history
func (k *Keys) ReadKey() (key rune, isAbort bool) {
	key, typed, ok := k.nextKey()
	if !ok {
		return rune(0), true
	}

	if key == inputrc.Esc && typed && len(k.buf) > 0 && (k.buf[0] == '[' || k.buf[0] == 'O') {
		k.mutex.Lock()
		k.buf = append([]byte{byte(inputrc.Esc)}, k.buf...)
		k.mutex.Unlock()

		return key, true
	}

	// Always mark those keys as matched, so that
	// if the macro engine is recording, it will
	// capture them
	k.matched = append(k.matched, key)

	return key, key == inputrc.Esc
}

// ReadLiteral returns the next key for a command that wants it as it is, and to
// which an escape is a key like any other. An arrow key is then an escape and
// two more keys, which stay in the stack. It returns false if there is no key
// to be had, because the input is closed or failed.
func (k *Keys) ReadLiteral() (key rune, ok bool) {
	key, _, ok = k.nextKey()
	if ok {
		k.matched = append(k.matched, key)
	}

	return key, ok
}

// nextKey removes the next key from the stack and returns it. It only reads
// stdin when the stack is empty, and then stores what it read behind the key.
// The typed value tells a key that was read on stdin from one fed by a macro.
func (k *Keys) nextKey() (key rune, typed, ok bool) {
	// A command run by a macro finds its argument in the macro.
	if len(k.macroKeys) > 0 {
		key = k.macroKeys[0]
		k.macroKeys = k.macroKeys[1:]

		return key, false, true
	}

	// The key might have been read along with the one that ran the command.
	// But when another goroutine is waiting for input, what is in the stack
	// is the start of a longer bind, and is not ours to take (see mustWait).
	if !k.waiting && len(k.buf) > 0 {
		k.mutex.Lock()
		defer k.mutex.Unlock()

		key, size := utf8.DecodeRune(k.buf)
		k.buf = k.buf[size:]

		return key, true, true
	}

	buf := k.readOnce()
	if len(buf) == 0 {
		return rune(0), false, false
	}

	key, size := utf8.DecodeRune(buf)
	k.store(buf[size:])

	return key, true, true
}

// store adds keys read on stdin to the end of the stack.
func (k *Keys) store(keyBuf []byte) {
	if len(keyBuf) == 0 {
		return
	}

	// When convert-meta is on, any meta-prefixed bind should
	// be stripped and replaced with an escape meta instead.
	if k.cfg != nil && k.cfg.GetBool("convert-meta") {
		keyBuf = []byte(strutil.ConvertMeta([]rune(string(keyBuf))))
	}

	k.mutex.Lock()
	k.buf = append(k.buf, keyBuf...)
	k.mutex.Unlock()
}

// readOnce blocks until there is some input on stdin and returns
// it without storing it, or nothing if the input is closed or failed.
func (k *Keys) readOnce() []byte {
	k.mutex.RLock()
	k.keysOnce = make(chan []byte)
	k.reading = true
	k.mutex.RUnlock()

	defer func() {
		k.mutex.RLock()
		k.reading = false
		k.mutex.RUnlock()
	}()

	if k.waiting {
		return <-k.keysOnce
	}

	// Read until we get an actual key: ignore async-refresh wakes
	// (errInputWake) and empty reads, which carry no key to return.
	for {
		buf, err := k.readInputFiltered()
		if err != nil && !errors.Is(err, errInputWake) {
			return nil
		}

		if len(buf) > 0 {
			return buf
		}
	}
}

// Pop removes the first byte in the key stack (first read) and returns it.
// It returns either a key and the empty boolean set to false, or if no keys
// are present, returns a zero rune and empty set to true.
// The key bytes returned by this function are not those that have been
// matched against the current command. The keys returned here are only
// keys that have not yet been dispatched. (ex: di" will match vim delete-to,
// then select-inside, but the quote won't match a command and will be passed
// to select-inside. This function Pop() will thus return the quote.)
func (k *Keys) Pop() (key byte, empty bool) {
	switch {
	case len(k.macroKeys) > 0:
		key = byte(k.macroKeys[0]) //nolint:gosec // G115: byte-keyed API; macro keys are control bytes, truncation is intentional.
		k.macroKeys = k.macroKeys[1:]
	case len(k.buf) > 0:
		key = k.buf[0]
		k.buf = k.buf[1:]
	default:
		return byte(0), true
	}

	k.matched = append(k.matched, rune(key))

	return key, false
}

// Caller returns the keys that have matched the command currently being ran.
func (k *Keys) Caller() (keys []rune) {
	return k.matched
}

// Feed can be used to directly add keys to the stack.
// If begin is true, the keys are added on the top of
// the stack, otherwise they are being appended to it.
//
// Fed keys are macro keys, which come before any typed key still in the
// stack. A macro is fed with begin set, so that it also goes before the rest
// of a macro that ran it (N-093).
func (k *Keys) Feed(begin bool, keys ...rune) {
	if len(keys) == 0 {
		return
	}

	keyBuf := []rune(string(keys))

	k.mutex.Lock()
	defer k.mutex.Unlock()

	if begin {
		k.macroKeys = append(keyBuf, k.macroKeys...)
	} else {
		k.macroKeys = append(k.macroKeys, keyBuf...)
	}
}

// cursorAnswer takes a cursor answer out of a read of stdin, for the probe
// that waits for it on k.cursor, and returns the keys that are left.
//
// An answer is taken only while a probe is waiting for one. Some keys look
// exactly like an answer: xterm sends Shift+F3 as ESC[1;2R and Ctrl+F3 as
// ESC[1;5R, which a terminal could equally send for row 1, column 2 or 5.
// Taking such a key for an answer when no probe asked for one used to send
// it on a channel that nobody reads, and the read blocked for good, Ctrl+C
// included (N-089). With no probe waiting, the bytes are keys.
//
// While a probe does wait, such a key still reads as an answer, as it always
// has: nothing in the bytes tells them apart. That window is one round trip
// to the terminal per repaint, and the probe's own reads (GetCursorPos, when
// no other routine is reading) share it.
func (k *Keys) cursorAnswer(input []byte) (keys []byte) {
	if k.cursorDue.Load() == 0 {
		return input
	}

	cursor, keys := k.extractCursorPos(input)
	if len(cursor) > 0 {
		k.cursor <- cursor
	}

	return keys
}

func (k *Keys) extractCursorPos(keys []byte) (cursor, remain []byte) {
	if !rxRcvCursorPos.Match(keys) {
		return cursor, keys
	}

	allCursors := rxRcvCursorPos.FindAll(keys, -1)
	cursor = allCursors[len(allCursors)-1]
	remain = rxRcvCursorPos.ReplaceAll(keys, nil)

	return
}
