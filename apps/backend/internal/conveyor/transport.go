package conveyor

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// BlagoTransport abstracts Blagorost synchronization (ADR-2: CLI in v1, WebSocket in v2).
type BlagoTransport interface {
	Pull(ctx context.Context, target string) error
	CreateIssue(ctx context.Context, componentID, title, desc string) (string, error)
	CreateRequirement(ctx context.Context, parentID, title, desc string) (string, error)
	PushPaths(ctx context.Context, targets []string) error
	Close()
}

type queuedOp struct {
	ctx  context.Context
	fn   func(context.Context) error
	done chan error
}

// CLITransport executes `blago` CLI commands sequentially through a single FIFO worker
// so concurrent agent mutations never corrupt `.blago/staging` or `.blago/index.json`.
type CLITransport struct {
	blagoBin string
	workDir  string

	queue     chan queuedOp
	stopOnce  sync.Once
	stopCh    chan struct{}
	wg        sync.WaitGroup
}

// NewCLITransport creates and starts a serialized FIFO CLI transport.
func NewCLITransport(blagoBin, workDir string) *CLITransport {
	if blagoBin == "" {
		blagoBin = "blago"
	}
	t := &CLITransport{
		blagoBin: blagoBin,
		workDir:  workDir,
		queue:    make(chan queuedOp, 64),
		stopCh:   make(chan struct{}),
	}
	t.wg.Add(1)
	go t.worker()
	return t
}

func (t *CLITransport) worker() {
	defer t.wg.Done()
	for {
		select {
		case <-t.stopCh:
			return
		case op := <-t.queue:
			if op.ctx.Err() != nil {
				op.done <- op.ctx.Err()
				continue
			}
			op.done <- op.fn(op.ctx)
		}
	}
}

// Close stops the FIFO worker cleanly.
func (t *CLITransport) Close() {
	t.stopOnce.Do(func() {
		close(t.stopCh)
		t.wg.Wait()
	})
}

func (t *CLITransport) enqueue(ctx context.Context, fn func(context.Context) error) error {
	done := make(chan error, 1)
	op := queuedOp{ctx: ctx, fn: fn, done: done}
	select {
	case <-t.stopCh:
		return fmt.Errorf("conveyor: blago transport closed")
	case <-ctx.Done():
		return ctx.Err()
	case t.queue <- op:
	}
	select {
	case err := <-done:
		return err
	case <-t.stopCh:
		return fmt.Errorf("conveyor: blago transport closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isolatedBlagoEnv(workDir string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+3)
	for _, kv := range base {
		if strings.HasPrefix(kv, "HOME=") {
			continue
		}
		out = append(out, kv)
	}
	if workDir != "" {
		out = append(out, "HOME="+workDir)
	}
	out = append(out, "NO_COLOR=1", "TERM=dumb")
	return out
}

func (t *CLITransport) runCLI(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, t.blagoBin, args...)
	cmd.Dir = t.workDir
	cmd.Env = isolatedBlagoEnv(t.workDir)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("blago %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

// Pull runs `blago pull [target]` in the FIFO queue.
func (t *CLITransport) Pull(ctx context.Context, target string) error {
	return t.enqueue(ctx, func(opCtx context.Context) error {
		args := []string{"pull"}
		if strings.TrimSpace(target) != "" {
			args = append(args, strings.TrimSpace(target))
		}
		_, err := t.runCLI(opCtx, args...)
		return err
	})
}

// CreateIssue creates a new Blagorost issue via `blago create issue` and pushes it.
func (t *CLITransport) CreateIssue(ctx context.Context, componentID, title, desc string) (string, error) {
	var rawOut string
	err := t.enqueue(ctx, func(opCtx context.Context) error {
		args := []string{"create", "issue", componentID, title}
		if strings.TrimSpace(desc) != "" {
			args = append(args, desc)
		}
		out, err := t.runCLI(opCtx, args...)
		rawOut = out
		if err != nil {
			return err
		}
		_, err = t.runCLI(opCtx, "push")
		return err
	})
	return strings.TrimSpace(rawOut), err
}

// CreateRequirement creates a new Blagorost requirement via `blago create req` and pushes it.
func (t *CLITransport) CreateRequirement(ctx context.Context, parentID, title, desc string) (string, error) {
	var rawOut string
	err := t.enqueue(ctx, func(opCtx context.Context) error {
		args := []string{"create", "req", parentID, title}
		if strings.TrimSpace(desc) != "" {
			args = append(args, desc)
		}
		out, err := t.runCLI(opCtx, args...)
		rawOut = out
		if err != nil {
			return err
		}
		_, err = t.runCLI(opCtx, "push")
		return err
	})
	return strings.TrimSpace(rawOut), err
}

// PushPaths runs `blago add <targets...>` followed by `blago push` sequentially in the FIFO queue.
func (t *CLITransport) PushPaths(ctx context.Context, targets []string) error {
	if len(targets) == 0 {
		return nil
	}
	return t.enqueue(ctx, func(opCtx context.Context) error {
		args := append([]string{"add"}, targets...)
		if _, err := t.runCLI(opCtx, args...); err != nil {
			return err
		}
		_, err := t.runCLI(opCtx, "push")
		return err
	})
}
