package computeruse

import (
	"context"
	"errors"
	"time"
)

// PowerShell only resolves and checks the path. The long-lived Go process
// owns the entire button-down interval, including cleanup on cancellation.
type dragPoint struct{ X, Y int32 }
type dragPlan struct {
	WindowID int64
	Bounds   struct{ Left, Top, Right, Bottom int32 }
	Points   []dragPoint
}

type dragMouse interface {
	position() (dragPoint, error)
	move(dragPoint) error
	check(dragPoint) error
	button(down bool) error
}

var dragChanged = errors.New("拖动目标或鼠标位置已变化，请重新读取应用状态")

func performDrag(ctx context.Context, m dragMouse, points []dragPoint) (err error) {
	if len(points) < 2 {
		return dragChanged
	}
	original, err := m.position()
	if err != nil {
		return err
	}
	for i, pt := range points {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.check(pt); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.move(pt); err != nil {
			return err
		}
		if i == 0 {
			defer func() { err = errors.Join(err, m.move(original)) }()
		}
		pos, posErr := m.position()
		if posErr != nil || pos != pt {
			return dragChanged
		}
		if err := m.check(pt); err != nil {
			return err
		}
		if i == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := m.button(true); err != nil {
				return err
			}
			defer func() { err = errors.Join(err, m.button(false)) }()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(12 * time.Millisecond):
		}
	}
	return nil
}
