package main

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Machines sign what they report, and the hub signs its answer. An address on
// the VPN only says which machine is talking, not which program on it: without
// a signature, any user there could speak for the machine.
//
// Nobody has to hand out a key for this. The machine and the hub each hold a
// WireGuard private key and know the other's public key, and that gives both
// the same secret. On the machine, only root can read its half.
//
// Every report signs a one-time text that the hub gave, so a report that
// somebody recorded cannot be sent again.

const (
	signHeader = "X-Wgm-Signature"
	onceHeader = "X-Wgm-Once"

	signedReport = "report"
	signedAnswer = "answer"
	// Downloads for an update. The signature is no key to them, but wg-m-core
	// then does not share the limits of its address with other programs.
	signedProgram = "program"
)

// reportKey is the same for (our private, their public) on both ends.
func reportKey(private wgtypes.Key, public string) ([]byte, error) {
	theirs, err := wgtypes.ParseKey(public)
	if err != nil {
		return nil, err
	}
	priv, err := ecdh.X25519().NewPrivateKey(private[:])
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(theirs[:])
	if err != nil {
		return nil, err
	}
	secret, err := priv.ECDH(pub)
	if err != nil {
		return nil, err
	}
	return hkdf.Key(sha256.New, secret, nil, "wg-m-core reports, version 1", sha256.Size)
}

func sign(key []byte, what, once string, body []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(what + "\n" + once + "\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func signed(key []byte, what, once string, body []byte, signature string) bool {
	return hmac.Equal([]byte(sign(key, what, once, body)), []byte(signature))
}
