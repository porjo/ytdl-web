package jobs

import (
	"context"
	"errors"
	"testing"
	"time"
)

type blockingWorker struct {
	started chan struct{}
	release chan struct{}
}

func (w *blockingWorker) Work(j *Job) {
	w.started <- struct{}{}
	<-w.release
}

func TestDispatcherRejectsWhenQueueFull(t *testing.T) {
	worker := &blockingWorker{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	d := NewDispatcher(worker, 1, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Start(ctx)

	if err := d.Enqueue(ctx, &Job{Payload: "one"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-worker.started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}

	if err := d.Enqueue(ctx, &Job{Payload: "two"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Enqueue(ctx, &Job{Payload: "three"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("Enqueue error = %v, want ErrQueueFull", err)
	}

	cancel()
	close(worker.release)
	select {
	case <-d.Done():
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not stop")
	}
}

func TestDispatcherEnqueueHonorsCanceledContext(t *testing.T) {
	d := NewDispatcher(&blockingWorker{}, 1, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := d.Enqueue(ctx, &Job{Payload: "one"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Enqueue error = %v, want context.Canceled", err)
	}
}

type panicWorker struct {
	done chan struct{}
}

func (w panicWorker) Work(j *Job) {
	defer close(w.done)
	panic("boom")
}

func TestDispatcherRecoversWorkerPanic(t *testing.T) {
	worker := panicWorker{done: make(chan struct{})}
	d := NewDispatcher(worker, 1, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go d.Start(ctx)

	if err := d.Enqueue(ctx, &Job{Payload: "one"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-worker.done:
	case <-time.After(time.Second):
		t.Fatal("worker did not run")
	}
	cancel()
	select {
	case <-d.Done():
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not stop after worker panic")
	}
}
