// credit: https://medium.com/@keigokida51/implementation-of-job-queue-model-using-goroutine-and-channel-092e08925bef

package jobs

import (
	"context"
	"errors"
	"log/slog"
	"sync"
)

var ErrQueueFull = errors.New("job queue full")

type Worker interface {
	Work(j *Job) // Work method defines the behavior of processing a job.
}

// Dispatcher represents a job dispatcher.
type Dispatcher struct {
	workerPool chan struct{} // Semaphore for limiting concurrent worker goroutines.
	jobQueue   chan *Job     // Bounded channel for queuing incoming jobs.
	worker     Worker        // Worker interface for processing jobs.
	done       chan struct{}
}

// NewDispatcher creates a new instance of a job dispatcher with the given
// worker concurrency and queue capacity.
func NewDispatcher(worker Worker, maxWorkers, queueSize int) *Dispatcher {
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	if queueSize < 1 {
		queueSize = 1
	}
	return &Dispatcher{
		workerPool: make(chan struct{}, maxWorkers),
		jobQueue:   make(chan *Job, queueSize),
		worker:     worker,
		done:       make(chan struct{}),
	}
}

// Start initiates the dispatcher to begin processing jobs.
// The dispatcher stops when ctx is cancelled and waits for active jobs.
func (d *Dispatcher) Start(ctx context.Context) {
	defer close(d.done)

	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		// Reserve a worker slot before taking a job so a queued job is not
		// removed from the bounded queue while all workers are busy.
		select {
		case <-ctx.Done():
			return
		case d.workerPool <- struct{}{}:
		}

		select {
		case <-ctx.Done():
			<-d.workerPool
			return
		case job := <-d.jobQueue:
			wg.Add(1)
			go func(job *Job) {
				defer wg.Done()
				defer func() { <-d.workerPool }()
				defer func() {
					if r := recover(); r != nil {
						slog.Error("job worker panic", "panic", r)
					}
				}()
				d.worker.Work(job)
			}(job)
		}
	}
}

// Done is closed once Start has returned and all active jobs have finished.
func (d *Dispatcher) Done() <-chan struct{} {
	return d.done
}

// Enqueue puts a job into the queue without blocking. It returns ErrQueueFull
// when the queue is at capacity, or ctx.Err() when the context is done.
func (d *Dispatcher) Enqueue(ctx context.Context, job *Job) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case d.jobQueue <- job:
		return nil
	default:
		return ErrQueueFull
	}
}
