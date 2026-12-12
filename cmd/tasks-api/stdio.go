package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
)

// One request in, one response out. A desktop client owns both pipes. The
// transport never binds, dials or forwards a caller-supplied host.
type stdioRequest struct {
	Method      string          `json:"method"`
	Path        string          `json:"path"`
	IfMatch     json.RawMessage `json:"if_match"`
	IfNoneMatch string          `json:"if_none_match"`
	Body        json.RawMessage `json:"body"`
}

type stdioResponse struct {
	Status int    `json:"status"`
	ETag   string `json:"etag,omitempty"`
	Body   any    `json:"body"`
}

// Leave room for the path and envelope around the API's 64 KiB body limit.
const maxFrame = 1 << 20

func serveStdio(in io.Reader, out io.Writer, host string, handler http.Handler) error {
	reader := bufio.NewReaderSize(in, maxFrame)
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	for {
		line, err := reader.ReadSlice('\n')
		oversize := err == bufio.ErrBufferFull
		for err == bufio.ErrBufferFull {
			// Drain the whole frame so its tail cannot become a new request.
			_, err = reader.ReadSlice('\n')
		}
		if err != nil && err != io.EOF {
			return err
		}
		if len(line) == 0 && err == io.EOF {
			return nil
		}
		var response stdioResponse
		if oversize {
			response = frameError(413, "payload_too_large", "The request line exceeds 1 MiB.")
		} else {
			response = dispatchFrame(line, host, handler)
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
}

func dispatchFrame(line []byte, host string, handler http.Handler) stdioResponse {
	var frame stdioRequest
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&frame) != nil || decoder.Decode(new(any)) != io.EOF {
		return frameError(400, "malformed_request", "Expected one JSON request object per line.")
	}
	if frame.Method == "" || !strings.HasPrefix(frame.Path, "/") ||
		strings.HasPrefix(frame.Path, "//") || strings.Contains(frame.Path, "#") {
		return frameError(400, "malformed_request", "Supply a method and a root-relative API path.")
	}
	req, err := http.NewRequest(frame.Method, "http://"+host+frame.Path, bytes.NewReader(frame.Body))
	if err != nil {
		return frameError(400, "malformed_request", "Invalid method or path.")
	}
	// Match the server's decoded path. An SSE stream would never finish a line.
	if req.URL.Path == "/api/v1/events" {
		return frameError(400, "unsupported_stream", "Events require HTTP. Poll /api/v1/meta over stdio.")
	}
	req.Header.Set("Content-Type", "application/json")
	// Optional project guards must distinguish omission from an explicitly
	// empty or null token. Neither can silently authorize an unguarded write.
	if frame.IfMatch != nil {
		var token string
		if json.Unmarshal(frame.IfMatch, &token) != nil {
			return frameError(400, "malformed_request", "Expected a string in if_match.")
		}
		if strings.TrimSpace(token) == "" {
			return frameError(422, "validation_failed", "Supply a non-empty revision in if_match.")
		}
		setCondition(req.Header, "If-Match", token)
	}
	setCondition(req.Header, "If-None-Match", frame.IfNoneMatch)

	// Capture the same handler's status, headers and envelope in memory.
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return stdioResponse{
		Status: recorder.Code,
		ETag:   strings.Trim(recorder.Header().Get("ETag"), `"`),
		Body:   json.RawMessage(recorder.Body.Bytes()),
	}
}

func setCondition(header http.Header, name, token string) {
	switch token {
	case "":
		return
	case "*":
		header.Set(name, token)
	default:
		header.Set(name, `"`+token+`"`)
	}
}

func frameError(status int, code, message string) stdioResponse {
	return stdioResponse{Status: status, Body: map[string]any{
		"error": map[string]any{"code": code, "message": message, "details": struct{}{}, "request_id": "stdio"},
	}}
}
