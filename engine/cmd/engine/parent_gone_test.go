package main

import (
	"io"
	"testing"
	"time"
)

func TestClosedWhenEOF(t *testing.T) {
	r, w := io.Pipe()
	done := closedWhenEOF(r)
	if _, err := w.Write([]byte("input is not a reason to stop")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("closed while the writer was still there")
	case <-time.After(50 * time.Millisecond):
	}
	_ = w.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not close after the writer went away")
	}
}
