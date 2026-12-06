package guest

import (
	"io"
	"sync"
)

// chunkWriter serializes writes from a bounded producer queue.
type chunkWriter struct {
	chunks chan []byte
	cancel chan struct{}
	done   chan struct{}

	cancelOnce sync.Once
	closeOnce  sync.Once
	err        error
}

func newChunkWriter(w io.Writer, depth int) *chunkWriter {
	cw := &chunkWriter{
		chunks: make(chan []byte, depth),
		cancel: make(chan struct{}),
		done:   make(chan struct{}),
	}
	go func() {
		defer close(cw.done)
		for {
			select {
			case <-cw.cancel:
				return
			default:
			}
			select {
			case <-cw.cancel:
				return
			case chunk, ok := <-cw.chunks:
				if !ok {
					return
				}
				n, err := w.Write(chunk)
				if err != nil {
					cw.err = err
					return
				}
				if n != len(chunk) {
					cw.err = io.ErrShortWrite
					return
				}
			}
		}
	}()
	return cw
}

func (cw *chunkWriter) Write(chunk []byte) error {
	select {
	case <-cw.done:
		return cw.err
	default:
	}
	select {
	case <-cw.done:
		return cw.err
	case cw.chunks <- chunk:
		return nil
	}
}

func (cw *chunkWriter) Err() error {
	select {
	case <-cw.done:
		return cw.err
	default:
		return nil
	}
}

func (cw *chunkWriter) Close() error {
	cw.closeOnce.Do(func() { close(cw.chunks) })
	<-cw.done
	return cw.err
}

func (cw *chunkWriter) Cancel() error {
	cw.cancelOnce.Do(func() { close(cw.cancel) })
	<-cw.done
	return cw.err
}
