//go:build wasip1 && tasks_reactor

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"unsafe"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/determinism"
)

// The reactor build lets a host keep one instance, and so the store's
// content-keyed parse cache, across frames:
//
//	GOOS=wasip1 GOARCH=wasm go build -tags timetzdata,tasks_reactor -buildmode=c-shared ./cmd/tasks-api
//
// Each call is one frame of tasks-api --stdio with the environment the host
// passes. The host writes into the buffer tasks_buffer returns, calls
// tasks_request and reads the response from tasks_buffer(0). Calls never
// overlap: an instance runs one export at a time. See docs/api/stdio.md,
// "One instance for many frames".
var reactorBuffer []byte

// tasks_buffer returns the start of a buffer of at least size bytes. Go's heap
// does not move, and the buffer stays referenced here, so the address is valid
// until the next tasks_buffer call with a larger size or the next
// tasks_request.
//
//go:wasmexport tasks_buffer
func reactorBufferAt(size int32) unsafe.Pointer {
	if size < 0 {
		return nil
	}
	if int(size) > cap(reactorBuffer) {
		reactorBuffer = make([]byte, size)
	}
	reactorBuffer = reactorBuffer[:cap(reactorBuffer)]
	if len(reactorBuffer) == 0 {
		return nil
	}
	return unsafe.Pointer(&reactorBuffer[0])
}

// tasks_request reads envLength bytes of NUL-separated NAME=value entries,
// then frameLength bytes of one request line, from the buffer. It writes the
// response line to the buffer and returns its length, or -1 when the frame
// cannot run: lengths outside the buffer, or a configuration that --stdio
// would refuse or warn about on stderr.
//
//go:wasmexport tasks_request
func reactorRequest(envLength, frameLength int32) int32 {
	if envLength < 0 || frameLength < 0 || int64(envLength)+int64(frameLength) > int64(len(reactorBuffer)) {
		return -1
	}
	env := determinism.Env{}
	for _, entry := range strings.Split(string(reactorBuffer[:envLength]), "\x00") {
		if index := strings.IndexByte(entry, '='); index > 0 {
			env[entry[:index]] = entry[index+1:]
		}
	}
	// Startup comes first, as in --stdio: a refused configuration refuses
	// every frame, whatever its size.
	server, ok := reactorServer(env)
	if !ok {
		return -1
	}
	var output []byte
	if int(frameLength) > maxSyncFrame {
		output = encodeFrame(frameError(413, "payload_too_large", "The request line exceeds 32 MiB."))
	} else {
		line := append([]byte(nil), reactorBuffer[envLength:envLength+frameLength]...)
		output = encodeFrame(dispatchFrame(line, "127.0.0.1:4747", server))
	}
	if output == nil {
		return -1
	}
	reactorBufferAt(int32(len(output)))
	copy(reactorBuffer, output)
	return int32(len(output))
}

// reactorServer is run(["--stdio"])'s startup, with two differences a
// single-line host never sees: a startup warning refuses the frame instead
// of going to stderr, and determinism sources (pinned IDs, a test clock)
// advance across frames of one instance rather than restarting with each
// process.
func reactorServer(env determinism.Env) (*engine, bool) {
	paths := config.Resolve("", env, nil)
	if !paths.Configured || len(paths.Warnings) > 0 {
		return nil, false
	}
	server, err := buildServer(paths, env, 4747, nil)
	return server, err == nil
}

// encodeFrame is serveStdio's encoder: one line, HTML left unescaped.
func encodeFrame(response stdioResponse) []byte {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(response) != nil {
		return nil
	}
	return out.Bytes()
}
