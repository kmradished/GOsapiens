package domain

import "errors"

// профиль не найден
var ErrProfileNotFound = errors.New("profile not found")

var (
	ErrSelfLike        = errors.New("cannot like your own profile")
	ErrInactiveProfile = errors.New("profile is inactive")
)
