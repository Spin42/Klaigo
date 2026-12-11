//go:build linux

// Package notify sends the wind-down desktop notification.
package notify

import (
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	iface = "org.freedesktop.Notifications"
	path  = "/org/freedesktop/Notifications"
)

// Send shows a notification with actions given as key/label pairs. on is
// called with the key of the action the person picks ("default" for a
// click on the body). It returns once the notification is shown; actions
// are delivered while the calling process lives.
func Send(title, body string, actions [][2]string, on func(key string)) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	var flat []string
	for _, a := range actions {
		flat = append(flat, a[0], a[1])
	}
	hints := map[string]dbus.Variant{
		"urgency":       dbus.MakeVariant(byte(1)),
		"desktop-entry": dbus.MakeVariant("klaigo"),
	}
	obj := conn.Object(iface, path)
	var id uint32
	if err := obj.Call(iface+".Notify", 0, "klaigo", uint32(0), "", title, body, flat, hints, int32(0)).Store(&id); err != nil {
		conn.Close()
		return err
	}
	if on == nil {
		conn.Close()
		return nil
	}
	_ = conn.AddMatchSignal(dbus.WithMatchInterface(iface), dbus.WithMatchObjectPath(path))
	ch := make(chan *dbus.Signal, 8)
	conn.Signal(ch)
	go func() {
		defer conn.Close()
		timeout := time.After(14 * time.Hour)
		for {
			select {
			case sig, ok := <-ch:
				if !ok {
					return
				}
				if len(sig.Body) < 2 {
					continue
				}
				if sid, _ := sig.Body[0].(uint32); sid != id {
					continue
				}
				switch sig.Name {
				case iface + ".ActionInvoked":
					if key, ok := sig.Body[1].(string); ok {
						on(key)
					}
					_ = obj.Call(iface+".CloseNotification", 0, id).Err
					return
				case iface + ".NotificationClosed":
					return
				}
			case <-timeout:
				return
			}
		}
	}()
	return nil
}
