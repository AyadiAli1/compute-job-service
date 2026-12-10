// Package worker executes queued jobs on a fixed number of goroutines.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	computejobv1 "github.com/AyadiAli1/compute-job-service/gen/go/computejob/v1"
	"github.com/AyadiAli1/compute-job-service/internal/job"
)

// ErrQueueFull is returned by Submit when no queue slot is free.
var ErrQueueFull = errors.New("job queue is full")

// Executor computes the result of a job spec. It must return ctx.Err()
// promptly once ctx is cancelled.
type Executor func(ctx context.Context, spec *computejobv1.JobSpec) (*computejobv1.JobResult, error)

// Pool runs jobs from a bounded queue on a fixed number of workers.
type Pool struct {
	store   *job.Store
	exec    Executor
	workers int
	logger  *slog.Logger
	queue   chan string // job IDs

	mu      sync.Mutex                    // guards sends to queue and the cancels map
	cancels map[string]context.CancelFunc // cancel functions of running jobs
	wg      sync.WaitGroup
}

// New creates a pool. Call Start to launch the workers.
func New(store *job.Store, exec Executor, workers, queueSize int, logger *slog.Logger) *Pool {
	return &Pool{
		store:   store,
		exec:    exec,
		workers: workers,
		logger:  logger,
		queue:   make(chan string, queueSize),
		cancels: make(map[string]context.CancelFunc),
	}
}

// Start launches the workers. They stop when ctx is cancelled, which also
// cancels all running jobs. Use Wait to block until all workers have exited.
func (p *Pool) Start(ctx context.Context) {
	for range p.workers {
		p.wg.Go(func() { p.work(ctx) })
	}
}

// Wait blocks until all workers have exited.
func (p *Pool) Wait() {
	p.wg.Wait()
}

// Submit creates a pending job and enqueues it. If the queue is full, no
// job is created and ErrQueueFull is returned.
func (p *Pool) Submit(spec *computejobv1.JobSpec) (job.Job, error) {
	// Holding mu makes "check for free slot" and "send" atomic: all senders
	// hold mu, and workers only ever remove items, so the send cannot block.
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.queue) == cap(p.queue) {
		return job.Job{}, ErrQueueFull
	}
	j := p.store.Create(spec)
	p.queue <- j.ID
	return j, nil
}

// Cancel cancels a pending or running job and returns its snapshot.
// It returns job.ErrNotFound or job.ErrInvalidTransition (job already finished).
func (p *Pool) Cancel(id string) (job.Job, error) {
	j, err := p.store.Transition(id, job.StateCancelled, nil)
	if err != nil {
		return j, err
	}

	p.mu.Lock()
	cancel, running := p.cancels[id]
	p.mu.Unlock()
	if running {
		cancel() // stops the executor; its result will be discarded
	}
	return j, nil
}

func (p *Pool) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-p.queue:
			p.run(ctx, id)
		}
	}
}

func (p *Pool) run(ctx context.Context, id string) {
	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Register the cancel function before the job becomes RUNNING, so a
	// concurrent Cancel always finds it.
	p.setCancel(id, cancel)
	defer p.setCancel(id, nil)

	j, err := p.store.Transition(id, job.StateRunning, nil)
	if err != nil {
		return // job was cancelled while it was pending
	}
	p.logger.Info("job started", "job_id", id)

	next, update := outcome(p.exec(jobCtx, j.Spec))
	if _, err := p.store.Transition(id, next, update); err != nil {
		// Expected if Cancel already moved the job to CANCELLED.
		if !errors.Is(err, job.ErrInvalidTransition) {
			p.logger.Error("failed to record job outcome", "job_id", id, "error", err)
		}
		return
	}
	p.logger.Info("job finished", "job_id", id, "state", next.String(),
		"duration", time.Since(j.StartedAt).String())
}

// outcome maps the executor result to the final job state.
func outcome(result *computejobv1.JobResult, err error) (job.State, func(*job.Job)) {
	switch {
	case err == nil:
		return job.StateSucceeded, func(j *job.Job) { j.Result = result }
	case errors.Is(err, context.Canceled):
		return job.StateCancelled, nil
	default:
		msg := err.Error()
		return job.StateFailed, func(j *job.Job) { j.ErrorMessage = msg }
	}
}

func (p *Pool) setCancel(id string, cancel context.CancelFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cancel == nil {
		delete(p.cancels, id)
		return
	}
	p.cancels[id] = cancel
}
