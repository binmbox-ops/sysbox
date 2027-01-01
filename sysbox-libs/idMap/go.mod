module github.com/nestybox/sysbox-libs/idMap

go 1.26.0

require (
	github.com/nestybox/sysbox-libs/linuxUtils v0.0.0-00010101000000-000000000000
	github.com/opencontainers/runtime-spec v1.0.2
	github.com/pkg/errors v0.8.1
	golang.org/x/sys v0.51.0
)

require (
	github.com/sirupsen/logrus v1.9.4 // indirect
	github.com/spf13/afero v1.4.1 // indirect
	golang.org/x/text v0.45.0 // indirect
	gopkg.in/hlandau/service.v1 v1.0.7 // indirect
)

replace github.com/nestybox/sysbox-libs/linuxUtils => ../linuxUtils
