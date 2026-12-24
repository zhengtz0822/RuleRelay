package main

import (
	"rule-relay/internal/wire"
	"rule-relay/server/receiver"
)

type relayConfig = receiver.Config
type relayClient = receiver.Client
type relayAccess = receiver.Access
type presenceEvent = receiver.PresenceEvent

var loadRelayConfig = receiver.LoadConfig
var newRelayHandler = receiver.StaticHandler
var createCertificate = receiver.CreateCertificate
var splice = wire.Splice
