package profile

import "github.com/travel-app/routekit/internal/config"

type FileStore struct{ Path string }

func (s FileStore) Load() (config.Config, error) { return config.Load(s.Path) }
func (s FileStore) Save(c config.Config) error   { return config.Save(s.Path, c) }
