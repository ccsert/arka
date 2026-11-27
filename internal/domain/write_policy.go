package domain

import "errors"

var ErrWritePolicy = errors.New("repository write policy")

type WritePolicy string

const (
	WriteAllow WritePolicy = "allow"
	WriteOnce  WritePolicy = "allow_once"
	WriteDeny  WritePolicy = "deny"
)

func (p WritePolicy) Default() WritePolicy {
	if p == "" {
		return WriteAllow
	}
	return p
}

func (p WritePolicy) Valid() bool { return p == WriteAllow || p == WriteOnce || p == WriteDeny }

func (r Repository) CheckWrite() error {
	if r.Type == RepoTypeHosted && r.WritePolicy == WriteDeny {
		return WritesDenied()
	}
	return nil
}

func WritesDenied() *Error {
	err := Forbidden("repository write policy denies writes")
	err.Cause = ErrWritePolicy
	return err
}
