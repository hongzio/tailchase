package app

import (
	"errors"
	"reflect"
)

// DeleteService removes a saved profile. The daemon stops its worker on its next poll.
func (s Store) DeleteService(name string) error {
	return s.deleteService(name, nil)
}

func (s Store) deleteService(name string, expected *Service) error {
	return s.Update(func(c *Config) error {
		service, ok := c.Services[name]
		if !ok {
			return errors.New("service not found")
		}
		if expected != nil && !reflect.DeepEqual(service, *expected) {
			return errors.New("service changed elsewhere; reopen the deletion confirmation")
		}
		delete(c.Services, name)
		return nil
	})
}
