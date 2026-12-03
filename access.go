package main

import (
	"context"
	"net/http"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
)

// readAction is what the caller of a read route must hold on the printer it
// reads: observe, the read action of the device role layer in the
// authorization vocabulary. It is listed under the manifest's `permissions`
// (this module reads devices as itself), and the manifest refuses an action
// named under both `permissions` and `checks`; access.check answers about an
// action of either list.
const readAction = "observe"

// callerAccess answers, for one request, which printers its caller may see.
// Each printer is asked about once per request.
type callerAccess struct {
	access  *accessapi.Client
	subject string
	seen    map[string]bool
}

func (a *app) callerAccessFor(r *http.Request) *callerAccess {
	return &callerAccess{access: a.access, subject: routesapi.PrincipalOf(r), seen: map[string]bool{}}
}

// maySee reports whether the caller may observe the printer. No access
// client, no printer, no caller and any error are a no. An empty subject is
// refused rather than asked about: access.check reads it as this instance,
// which observes the whole fleet.
func (c *callerAccess) maySee(ctx context.Context, printer string) bool {
	if printer == "" || c.subject == "" || c.access == nil {
		return false
	}
	if allowed, asked := c.seen[printer]; asked {
		return allowed
	}
	d, err := c.access.Check(ctx, accessapi.CheckParams{
		Subject: c.subject, Action: readAction, ObjectType: "device", ObjectID: printer,
	})
	allowed := err == nil && d.Allowed
	c.seen[printer] = allowed
	return allowed
}

// maySeeOr403 is maySee for a printer the caller named, writing 403 when not.
// The answer is the same for a printer this server does not hold.
func (c *callerAccess) maySeeOr403(w http.ResponseWriter, r *http.Request, printer string) bool {
	if c.maySee(r.Context(), printer) {
		return true
	}
	http.Error(w, `{"error":"the caller may not see this printer"}`, http.StatusForbidden)
	return false
}

// rtspCamera is the camera a history entry names for a frame of the
// printer's RTSP source.
const rtspCamera = "rtsp"

// maySeeFrame reports whether the caller may see a frame taken of printer by
// camera: observe on the printer, and on the camera too, since a Connect
// camera is a device of its own, whose grants an administrator may withdraw
// apart from the printer's. A frame of the printer's RTSP source comes from
// the stream the administrator assigned to that printer (camera_streams),
// so observing the printer covers it. A frame that names no camera is shown
// to nobody.
func (c *callerAccess) maySeeFrame(ctx context.Context, printer, camera string) bool {
	if camera == "" || !c.maySee(ctx, printer) {
		return false
	}
	return camera == rtspCamera || c.maySee(ctx, camera)
}
