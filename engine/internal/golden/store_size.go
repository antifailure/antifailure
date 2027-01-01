package golden

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// exactly reads body and fails when it does not hold size bytes. It fails before it hands
// out the last of them, because a server that has them all has saved the copy already. A
// size below zero means that nobody knows it, and then only an error of body counts.
func exactly(body io.Reader, size int64) io.Reader {
	if size < 0 {
		return body
	}
	return &exactReader{body: bufio.NewReader(body), size: size}
}

// exactRequest makes req fail when its body does not hold size bytes, and keeps the way
// net/http starts a body again, so that a connection that was closed gets a second try.
func exactRequest(req *http.Request, size int64) error {
	if size < 0 || req.Body == nil {
		return nil
	}
	if size == 0 {
		// A length of zero with a body counts as unknown and is sent in chunks, which
		// Azure refuses, so an empty body is no body.
		if _, err := io.ReadAll(exactly(req.Body, size)); err != nil {
			return err
		}
		req.Body = http.NoBody
		req.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
		req.ContentLength = 0
		return nil
	}
	wrap := func(body io.ReadCloser) io.ReadCloser {
		return struct {
			io.Reader
			io.Closer
		}{exactly(body, size), body}
	}
	if again := req.GetBody; again != nil {
		req.GetBody = func() (io.ReadCloser, error) {
			body, err := again()
			if err != nil {
				return nil, err
			}
			return wrap(body), nil
		}
	}
	req.Body = wrap(req.Body)
	req.ContentLength = size
	return nil
}

type exactReader struct {
	body       *bufio.Reader
	size, read int64
}

func (r *exactReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	left := r.size - r.read
	if int64(len(p)) > left {
		p = p[:left]
	}
	n := 0
	if left > 0 {
		var err error
		n, err = r.body.Read(p)
		if errors.Is(err, io.EOF) {
			return 0, fmt.Errorf("%d of %d bytes arrived", r.read, r.size)
		}
		if err != nil {
			return 0, err
		}
	}
	if int64(n) == left {
		if _, err := r.body.Peek(1); err == nil {
			return 0, fmt.Errorf("more than the %d bytes it was said to have arrived", r.size)
		} else if !errors.Is(err, io.EOF) {
			return 0, err
		}
	}
	r.read += int64(n)
	if left == 0 {
		return 0, io.EOF
	}
	return n, nil
}
