package radar

import (
	"context"
	"errors"
	"time"
)

const Step = 5 * time.Minute

var ErrNotPublished = errors.New("not published yet")

type Source interface {
	Name() string
	Frame(ctx context.Context, t time.Time) (*Frame, error)
}
