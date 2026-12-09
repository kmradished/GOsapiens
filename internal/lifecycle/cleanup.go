package lifecycle

import "errors"

// Cleanup принадлежит сборке приложения: ресурс добавляется сразу после создания.
type Cleanup struct{ steps []func() error }

func (c *Cleanup) Add(close func() error) { c.steps = append(c.steps, close) }

func (c *Cleanup) Close() error {
	var result error
	for i := len(c.steps) - 1; i >= 0; i-- {
		result = errors.Join(result, c.steps[i]())
	}
	c.steps = nil
	return result
}
