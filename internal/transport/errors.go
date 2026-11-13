package transport

// TransportError is Composer's TransportException: a failed request with its status and response.
type TransportError struct {
	Message    string
	StatusCode int
	Headers    []string
	Body       []byte
	// MaxFileSizeExceeded is MaxFileSizeExceededException, which downloads never retry.
	MaxFileSizeExceeded bool
}

func (e *TransportError) Error() string {
	return e.Message
}
