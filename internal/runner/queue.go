package runner

import (
	"context"
	"errors"
	"strings"
)

// queuedItem is one chat input waiting to be delivered. It is a value type with
// a stable id: the snapshot lists these so the reader can edit or delete a row,
// which a channel could not do.
type queuedItem struct {
	ID   int64
	Text string
}

func (w *worker) queueCapacity() int {
	if w.queueCap > 0 {
		return w.queueCap
	}
	return queueLimit
}

// queuedItemsLocked lists the waiting inputs in delivery order: tasks first,
// then steering. Caller holds m.mu.
func (w *worker) queuedItemsLocked() []QueuedMessage {
	if len(w.tasks) == 0 && len(w.steering) == 0 {
		return nil
	}
	out := make([]QueuedMessage, 0, len(w.tasks)+len(w.steering))
	for _, it := range w.tasks {
		out = append(out, QueuedMessage{ID: it.ID, Text: it.Text, Kind: "task"})
	}
	for _, it := range w.steering {
		out = append(out, QueuedMessage{ID: it.ID, Text: it.Text, Kind: "steer"})
	}
	return out
}

// signalLocked wakes a blocked consumer. Caller holds m.mu.
func (w *worker) signalLocked() {
	if w.wake == nil {
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// enqueueTaskLocked appends a queued instruction. Caller holds m.mu.
func (w *worker) enqueueTaskLocked(text string) error {
	if len(w.tasks)+len(w.steering) >= w.queueCapacity() {
		return ErrQueueFull
	}
	w.queueSeq++
	w.tasks = append(w.tasks, queuedItem{ID: w.queueSeq, Text: text})
	w.signalLocked()
	return nil
}

// enqueueSteerLocked appends a mid-run steering message. Caller holds m.mu.
func (w *worker) enqueueSteerLocked(text string) error {
	if len(w.tasks)+len(w.steering) >= w.queueCapacity() {
		return ErrQueueFull
	}
	w.queueSeq++
	w.steering = append(w.steering, queuedItem{ID: w.queueSeq, Text: text})
	w.signalLocked()
	return nil
}

// takeTask blocks until a queued instruction is available or ctx ends.
func (w *worker) takeTask(ctx context.Context) (string, error) {
	for {
		w.m.mu.Lock()
		if len(w.tasks) > 0 {
			it := w.tasks[0]
			w.tasks = w.tasks[1:]
			w.m.mu.Unlock()
			return it.Text, nil
		}
		wake := w.wake
		w.m.mu.Unlock()
		if wake == nil {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// takeAny blocks until either a queued instruction or a steering message is
// available (tasks first), or ctx ends. It backs the chat loop's wait for the
// next instruction.
func (w *worker) takeAny(ctx context.Context) (string, error) {
	for {
		w.m.mu.Lock()
		if len(w.tasks) > 0 {
			it := w.tasks[0]
			w.tasks = w.tasks[1:]
			w.m.mu.Unlock()
			return it.Text, nil
		}
		if len(w.steering) > 0 {
			it := w.steering[0]
			w.steering = w.steering[1:]
			w.m.mu.Unlock()
			return it.Text, nil
		}
		wake := w.wake
		w.m.mu.Unlock()
		if wake == nil {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// UpdateQueued replaces the text of one waiting input, addressed by its stable
// id. A queued instruction must stay a valid instruction; steering cannot be a
// slash command, matching the rules Send and Steer enforce.
func (m *Manager) UpdateQueued(name string, id int64, text string) error {
	if err := validate(text); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	w := m.entries[name]
	if w == nil {
		return ErrNotFound
	}
	for i := range w.tasks {
		if w.tasks[i].ID == id {
			w.tasks[i].Text = text
			w.emitLocked("queued", nil)
			return nil
		}
	}
	for i := range w.steering {
		if w.steering[i].ID == id {
			if strings.HasPrefix(strings.TrimSpace(text), "/") {
				return errors.New("slash commands cannot steer")
			}
			w.steering[i].Text = text
			w.emitLocked("queued", nil)
			return nil
		}
	}
	return ErrNotFound
}

// DeleteQueued drops one waiting input. The worker keeps running; it simply
// never receives that message.
func (m *Manager) DeleteQueued(name string, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	w := m.entries[name]
	if w == nil {
		return ErrNotFound
	}
	for i := range w.tasks {
		if w.tasks[i].ID == id {
			w.tasks = append(w.tasks[:i], w.tasks[i+1:]...)
			w.emitLocked("queued", nil)
			return nil
		}
	}
	for i := range w.steering {
		if w.steering[i].ID == id {
			w.steering = append(w.steering[:i], w.steering[i+1:]...)
			w.emitLocked("queued", nil)
			return nil
		}
	}
	return ErrNotFound
}
