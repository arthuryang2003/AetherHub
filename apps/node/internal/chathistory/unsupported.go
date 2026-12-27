//go:build !windows

package chathistory

import "context"

func localBase() (string, error) { return "", ErrUnsupported }

func (s *Store) use(context.Context, func(*archive) (bool, error)) error { return ErrUnsupported }

func (s *Store) clear(context.Context) error { return ErrUnsupported }
