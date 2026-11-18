package transport

import "github.com/WendellAdriel/pico/internal/ui"

// TransportError is Composer's TransportException: a failed request with its status and response.
type TransportError struct {
	Message    string
	StatusCode int
	Headers    []string
	Body       []byte
	// MaxFileSizeExceeded is MaxFileSizeExceededException, which downloads never retry.
	MaxFileSizeExceeded bool
}

func (e *TransportError) Card() ui.Card {
	title := "Download failed"
	switch {
	case e.MaxFileSizeExceeded:
		title = "Download too large"
	case e.StatusCode == 401 || e.StatusCode == 403:
		title = "Access denied"
	case e.StatusCode == 404:
		title = "Not found"
	case e.StatusCode >= 500:
		title = "The server failed"
	}
	return ui.Card{Tone: ui.ToneError, Title: title, Body: []string{ui.Escape(e.Message)}}
}

func (e *TransportError) Error() string {
	return e.Message
}
