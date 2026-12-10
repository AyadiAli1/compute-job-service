package worker

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	computejobv1 "github.com/AyadiAli1/compute-job-service/gen/go/computejob/v1"
	"github.com/AyadiAli1/compute-job-service/internal/job"
)

// newPool returns a pool with a discarding logger. It is not started.
func newPool(exec Executor, workers, queueSize int) (*Pool, *job.Store) {
	store := job.NewStore()
	return New(store, exec, workers, queueSize, slog.New(slog.DiscardHandler)), store
}

// startPool starts p and stops it when the test ends.
func startPool(t *testing.T, p *Pool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	p.Start(ctx)
	t.Cleanup(func() {
		cancel()
		p.Wait()
	})
}

// waitForTerminal blocks until the job reaches a terminal state.
func waitForTerminal(t *testing.T, s *job.Store, id string) job.Job {
	t.Helper()
	last, updates, cancel, err := s.Watch(id)
	if err != nil {
		t.Fatalf("Watch() error = %v", err)
	}
	defer cancel()

	timeout := time.After(2 * time.Second)
	for !last.State.IsTerminal() {
		select {
		case j := <-updates:
			last = j
		case <-timeout:
			t.Fatalf("job %s did not finish, last state %s", id, last.State)
		}
	}
	return last
}

// blockingExec signals on started and then blocks until ctx is cancelled.
func blockingExec(started chan<- struct{}) Executor {
	return func(ctx context.Context, _ *computejobv1.JobSpec) (*computejobv1.JobResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
}

func TestPoolRunsJob(t *testing.T) {
	t.Parallel()
	p, store := newPool(func(context.Context, *computejobv1.JobSpec) (*computejobv1.JobResult, error) {
		return &computejobv1.JobResult{}, nil
	}, 2, 10)
	startPool(t, p)

	j, err := p.Submit(nil)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	got := waitForTerminal(t, store, j.ID)
	if got.State != job.StateSucceeded || got.Result == nil {
		t.Errorf("got state %s, result %v; want SUCCEEDED with result", got.State, got.Result)
	}
}

func TestPoolRecordsFailure(t *testing.T) {
	t.Parallel()
	p, store := newPool(func(context.Context, *computejobv1.JobSpec) (*computejobv1.JobResult, error) {
		return nil, errors.New("boom")
	}, 1, 10)
	startPool(t, p)

	j, _ := p.Submit(nil)
	got := waitForTerminal(t, store, j.ID)
	if got.State != job.StateFailed || got.ErrorMessage != "boom" {
		t.Errorf("got (%s, %q), want (FAILED, \"boom\")", got.State, got.ErrorMessage)
	}
}

func TestPoolCancelRunningJob(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	p, store := newPool(blockingExec(started), 1, 10)
	startPool(t, p)

	j, _ := p.Submit(nil)
	<-started // the executor is now running

	cancelled, err := p.Cancel(j.ID)
	if err != nil || cancelled.State != job.StateCancelled {
		t.Fatalf("Cancel() = (%s, %v), want (CANCELLED, nil)", cancelled.State, err)
	}
	if got := waitForTerminal(t, store, j.ID); got.State != job.StateCancelled {
		t.Errorf("final state = %s, want CANCELLED", got.State)
	}
}

func TestPoolCancelPendingJob(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	calls := 0 // only accessed by the single worker goroutine
	p, store := newPool(func(context.Context, *computejobv1.JobSpec) (*computejobv1.JobResult, error) {
		calls++
		started <- struct{}{}
		<-release
		return &computejobv1.JobResult{}, nil
	}, 1, 10)
	startPool(t, p)

	first, _ := p.Submit(nil)
	<-started // the single worker is busy with the first job
	second, _ := p.Submit(nil)
	if _, err := p.Cancel(second.ID); err != nil {
		t.Fatalf("Cancel(pending) error = %v", err)
	}
	third, _ := p.Submit(nil)

	close(release)
	waitForTerminal(t, store, first.ID)
	waitForTerminal(t, store, third.ID) // FIFO: second was dequeued before third

	if got, _ := store.Get(second.ID); got.State != job.StateCancelled {
		t.Errorf("second job state = %s, want CANCELLED", got.State)
	}
	if calls != 2 {
		t.Errorf("executor called %d times, want 2 (cancelled job must be skipped)", calls)
	}
}

func TestPoolQueueFull(t *testing.T) {
	t.Parallel()
	p, _ := newPool(nil, 1, 1) // not started: nothing drains the queue

	if _, err := p.Submit(nil); err != nil {
		t.Fatalf("first Submit() error = %v", err)
	}
	j, err := p.Submit(nil)
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("second Submit() error = %v, want ErrQueueFull", err)
	}
	if j.ID != "" {
		t.Errorf("rejected submit created job %q", j.ID)
	}
}

func TestPoolCancelErrors(t *testing.T) {
	t.Parallel()
	p, store := newPool(func(context.Context, *computejobv1.JobSpec) (*computejobv1.JobResult, error) {
		return &computejobv1.JobResult{}, nil
	}, 1, 10)
	startPool(t, p)

	if _, err := p.Cancel("does-not-exist"); !errors.Is(err, job.ErrNotFound) {
		t.Errorf("Cancel(unknown) error = %v, want job.ErrNotFound", err)
	}

	j, _ := p.Submit(nil)
	waitForTerminal(t, store, j.ID)
	if _, err := p.Cancel(j.ID); !errors.Is(err, job.ErrInvalidTransition) {
		t.Errorf("Cancel(finished) error = %v, want job.ErrInvalidTransition", err)
	}
}

func TestPoolShutdownCancelsRunningJobs(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	p, store := newPool(blockingExec(started), 1, 10)

	ctx, cancel := context.WithCancel(context.Background())
	p.Start(ctx)

	j, _ := p.Submit(nil)
	<-started
	cancel() // simulate server shutdown
	p.Wait()

	if got, _ := store.Get(j.ID); got.State != job.StateCancelled {
		t.Errorf("state after shutdown = %s, want CANCELLED", got.State)
	}
}
