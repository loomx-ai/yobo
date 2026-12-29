package bots

import "errors"

func ValidateName(name string) error {
	if name == "" || len(name) > 60 {
		return errors.New("The Bot name is empty or too long.")
	}
	return nil
}
