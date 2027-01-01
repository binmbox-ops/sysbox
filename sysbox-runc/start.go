package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/opencontainers/runc/libcontainer"
	"github.com/sirupsen/logrus"
	"github.com/urfave/cli"
)

var startCommand = cli.Command{
	Name:  "start",
	Usage: "executes the user defined process in a created system container",
	ArgsUsage: `<container-id>

Where "<container-id>" is your name for the instance of the system container that you
are starting. The name you provide for the container instance must be unique on
your host.`,
	Description: `The start command executes the user defined process in a created container.`,
	Action: func(context *cli.Context) error {
		if err := checkArgs(context, 1, exactArgs); err != nil {
			return err
		}
		container, err := getContainer(context)
		if err != nil {
			return err
		}
		status, err := container.Status()
		if err != nil {
			return err
		}
		switch status {
		case libcontainer.Created:
			// sysbox-runc: perform the Docker embedded-DNS aliasing that the
			// create-time switch could not perform when the container's network
			// is configured only after task creation (Docker Engine >= 28).
			// A failure here is not fatal: the container keeps the create-time
			// (unswitched) DNS configuration, as it would without this fix.
			// See Sysbox issue #1063.
			if d, ok := container.(interface{ SwitchDockerDnsAtStart() error }); ok {
				if err := d.SwitchDockerDnsAtStart(); err != nil {
					logrus.Warnf("failed to switch the Docker DNS IP at container start: %v", err)
				}
			}
			notifySocket, err := notifySocketStart(context, os.Getenv("NOTIFY_SOCKET"), container.ID())
			if err != nil {
				return err
			}
			if err := container.Exec(); err != nil {
				return err
			}
			if notifySocket != nil {
				return notifySocket.waitForContainer(container)
			}
			return nil
		case libcontainer.Stopped:
			return errors.New("cannot start a container that has stopped")
		case libcontainer.Running:
			return errors.New("cannot start an already running container")
		default:
			return fmt.Errorf("cannot start a container in the %s state\n", status)
		}
	},
}
