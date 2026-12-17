package mobile

import "github.com/hongzio/tailchase/internal/app"

// SuggestDeviceName derives a valid device name from Android's user-visible
// device name, falling back to the model and then to "android".
func SuggestDeviceName(deviceName, model string) string {
	return app.SuggestDeviceName(deviceName, app.SuggestDeviceName(model, "android"))
}
