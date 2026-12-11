package crypto

import (
	"bytes"
	"testing"
	"time"
)

func TestInviteTokenRoundTrip(t *testing.T) {
	key, err := GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}
	tok, err := EncodeInviteToken(key, []string{"1.2.3.4:17071", "1.2.3.4:17071", " 10.0.0.1:17071 "})
	if err != nil {
		t.Fatalf("EncodeInviteToken: %v", err)
	}
	gotKey, gotSeeds, err := DecodeInviteToken(tok)
	if err != nil {
		t.Fatalf("DecodeInviteToken: %v", err)
	}
	if !bytes.Equal(key, gotKey) {
		t.Fatalf("network key mismatch")
	}
	if len(gotSeeds) != 2 || gotSeeds[0] != "1.2.3.4:17071" || gotSeeds[1] != "10.0.0.1:17071" {
		t.Fatalf("unexpected seeds: %#v", gotSeeds)
	}
}

func TestDeterministicCertsAndMTLS(t *testing.T) {
	key, err := GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}
	cert1, err := DeriveNodeTLSCert(key, "node-alpha")
	if err != nil {
		t.Fatalf("DeriveNodeTLSCert 1: %v", err)
	}
	cert2, err := DeriveNodeTLSCert(key, "node-alpha")
	if err != nil {
		t.Fatalf("DeriveNodeTLSCert 2: %v", err)
	}
	if cert1.SHA256Hex != cert2.SHA256Hex || !bytes.Equal(cert1.CertDER, cert2.CertDER) {
		t.Fatalf("node cert is not deterministic")
	}
	otherCert, err := DeriveNodeTLSCert(key, "node-beta")
	if err != nil {
		t.Fatalf("DeriveNodeTLSCert beta: %v", err)
	}
	if otherCert.SHA256Hex == cert1.SHA256Hex {
		t.Fatalf("distinct nodes should produce distinct certs")
	}
}

func TestPasswordAndSessionTokens(t *testing.T) {
	key, err := GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}
	hash, err := HashPassword("s3cr3t-pass")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword("s3cr3t-pass", hash) {
		t.Fatalf("expected valid password")
	}
	if VerifyPassword("wrong-pass", hash) {
		t.Fatalf("expected invalid password")
	}
	token, err := IssueSessionToken(key, hash, time.Hour)
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}
	if !VerifySessionToken(key, hash, token) {
		t.Fatalf("expected valid session token")
	}
	newHash, err := HashPassword("another-pass")
	if err != nil {
		t.Fatalf("HashPassword 2: %v", err)
	}
	if VerifySessionToken(key, newHash, token) {
		t.Fatalf("old session token should be invalid after password change")
	}
}

func TestIdentityCertAndMTLSBinding(t *testing.T) {
	key, err := GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}
	id, err := GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("GenerateNodeIdentity: %v", err)
	}
	cert, err := IssueNodeIdentityCert(key, id)
	if err != nil {
		t.Fatalf("IssueNodeIdentityCert: %v", err)
	}
	gotID, gotPub, err := PeerNodeIDFromCert(cert.X509Cert)
	if err != nil {
		t.Fatalf("PeerNodeIDFromCert: %v", err)
	}
	if gotID != id.NodeID || !bytes.Equal(gotPub, id.PublicKey) {
		t.Fatalf("identity mismatch: got=%s want=%s", gotID, id.NodeID)
	}
	srv, cli, err := NewIdentityTLSConfigs(key, id, "portrait/1")
	if err != nil || srv == nil || cli == nil {
		t.Fatalf("NewIdentityTLSConfigs: %v", err)
	}
}
