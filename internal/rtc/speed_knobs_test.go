package rtc

import "github.com/pion/transport/v5"

// SetSpeedKnobs changes what TestSpeed, which is outside this package, varies
// in the links made from now on. No link may be in the making when it or the
// returned function is called. The latter puts the old values back.
func SetSpeedKnobs(receive uint32, tune func(transport.UDPConn)) (restore func()) {
	oldReceive, oldTune := receiveBuffer, tuneSocket
	receiveBuffer, tuneSocket = receive, tune
	return func() { receiveBuffer, tuneSocket = oldReceive, oldTune }
}
