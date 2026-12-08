package manager

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
)

// fakeRegistry is a small Registry implementation used by cache and lockfile
// tests. It never touches the network.
type fakeRegistry struct {
	data  []byte
	err   error
	calls atomic.Int32
}

func (f *fakeRegistry) Download(ctx context.Context, _ Artifact, dst io.Writer) (Integrity, error) {
	if err := ctx.Err(); err != nil {
		return Integrity{}, err
	}
	f.calls.Add(1)
	if f.err != nil {
		return Integrity{}, f.err
	}
	if _, err := dst.Write(f.data); err != nil {
		return Integrity{}, err
	}
	return SHA256Integrity(f.data), nil
}

var errFakeRegistry = errors.New("fake registry failure")
