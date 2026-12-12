package crypto

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	NetworkKeySize    = 32
	InviteTokenPrefix = "prt1_"
	MeshCommonDNS     = "mesh.portrait.internal"
)

type NodeIdentity struct {
	NodeID     string             `json:"nodeId"`
	PublicKey  ed25519.PublicKey  `json:"publicKey"`
	PrivateKey ed25519.PrivateKey `json:"privateKey"`
}

type InvitePayload struct {
	Version    int      `json:"v"`
	NetworkKey string   `json:"k"`
	Seeds      []string `json:"s"`
}

type DerivedCert struct {
	CertPEM    string
	KeyPEM     string
	CertDER    []byte
	SHA256Hex  string
	TLSCert    tls.Certificate
	X509Cert   *x509.Certificate
	PrivateKey ed25519.PrivateKey
}

func GenerateNetworkKey() ([]byte, error) {
	key := make([]byte, NetworkKeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	return key, nil
}

func GenerateNodeIdentity() (*NodeIdentity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &NodeIdentity{
		NodeID:     NodeIDFromPublicKey(pub),
		PublicKey:  pub,
		PrivateKey: priv,
	}, nil
}

func NodeIDFromPublicKey(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

func SignData(priv ed25519.PrivateKey, data []byte) []byte {
	return ed25519.Sign(priv, data)
}

func VerifySignature(pub ed25519.PublicKey, data, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, data, sig)
}

func EncodeInviteToken(networkKey []byte, seeds []string) (string, error) {
	if len(networkKey) != NetworkKeySize {
		return "", errors.New("invalid network key length")
	}
	cleanSeeds := make([]string, 0, len(seeds))
	seen := make(map[string]struct{}, len(seeds))
	for _, addr := range seeds {
		trimmed := strings.TrimSpace(addr)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		cleanSeeds = append(cleanSeeds, trimmed)
	}
	payload := InvitePayload{
		Version:    1,
		NetworkKey: base64.RawURLEncoding.EncodeToString(networkKey),
		Seeds:      cleanSeeds,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return InviteTokenPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ExtractInviteToken extracts an invite token from either a bare token or a
// full CLI command such as "portrait join <token> --nat".
func ExtractInviteToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, field := range strings.Fields(trimmed) {
		clean := strings.Trim(field, `"'`+"`")
		if strings.HasPrefix(clean, InviteTokenPrefix) {
			return clean
		}
	}
	return strings.Trim(trimmed, `"'`+"`")
}

func DecodeInviteToken(token string) ([]byte, []string, error) {
	trimmed := strings.TrimSpace(token)
	if !strings.HasPrefix(trimmed, InviteTokenPrefix) {
		return nil, nil, errors.New("invalid invite token prefix")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(trimmed, InviteTokenPrefix))
	if err != nil {
		return nil, nil, fmt.Errorf("decode invite token: %w", err)
	}
	var payload InvitePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, fmt.Errorf("parse invite token: %w", err)
	}
	if payload.Version != 1 {
		return nil, nil, fmt.Errorf("unsupported invite token version: %d", payload.Version)
	}
	key, err := base64.RawURLEncoding.DecodeString(payload.NetworkKey)
	if err != nil || len(key) != NetworkKeySize {
		return nil, nil, errors.New("invalid network key in invite token")
	}
	return key, payload.Seeds, nil
}

func DeriveBytes(networkKey []byte, purpose string) []byte {
	mac := hmac.New(sha256.New, networkKey)
	mac.Write([]byte(purpose))
	return mac.Sum(nil)
}

func DeriveUUID(networkKey []byte, purpose string) string {
	sum := DeriveBytes(networkKey, "portrait:uuid:"+purpose)
	var raw [16]byte
	copy(raw[:], sum[:16])
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

func DeriveSecret(networkKey []byte, purpose string) string {
	sum := DeriveBytes(networkKey, "portrait:secret:"+purpose)
	return base64.RawURLEncoding.EncodeToString(sum[:24])
}

type deterministicReader struct {
	seed    []byte
	counter uint64
	buf     []byte
}

func newDeterministicReader(seed []byte) *deterministicReader {
	return &deterministicReader{seed: seed}
}

func (r *deterministicReader) Read(dst []byte) (int, error) {
	written := 0
	for written < len(dst) {
		if len(r.buf) == 0 {
			var ctr [8]byte
			binary.BigEndian.PutUint64(ctr[:], r.counter)
			r.counter++
			mac := hmac.New(sha256.New, r.seed)
			mac.Write(ctr[:])
			r.buf = mac.Sum(nil)
		}
		copied := copy(dst[written:], r.buf)
		r.buf = r.buf[copied:]
		written += copied
	}
	return written, nil
}

func deterministicSerial(networkKey []byte, purpose string) *big.Int {
	sum := DeriveBytes(networkKey, "portrait:serial:"+purpose)
	serialBytes := make([]byte, 16)
	copy(serialBytes, sum[:16])
	serialBytes[0] &= 0x7f
	if serialBytes[0] == 0 {
		serialBytes[0] = 1
	}
	return new(big.Int).SetBytes(serialBytes)
}

func DeriveNetworkCA(networkKey []byte) (*DerivedCert, error) {
	if len(networkKey) != NetworkKeySize {
		return nil, errors.New("invalid network key length")
	}
	seed := DeriveBytes(networkKey, "portrait:ca-ed25519")
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	notBefore := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	notAfter := time.Date(2045, 1, 1, 0, 0, 0, 0, time.UTC)

	tmpl := &x509.Certificate{
		SerialNumber: deterministicSerial(networkKey, "ca"),
		Subject: pkix.Name{
			CommonName:   "Portrait Mesh CA",
			Organization: []string{"Portrait"},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(newDeterministicReader(DeriveBytes(networkKey, "portrait:ca-rng")), tmpl, tmpl, pub, priv)
	if err != nil {
		return nil, err
	}
	return buildDerivedCert(der, priv)
}

func DeriveNodeTLSCert(networkKey []byte, nodeID string) (*DerivedCert, error) {
	ca, err := DeriveNetworkCA(networkKey)
	if err != nil {
		return nil, err
	}
	seed := DeriveBytes(networkKey, "portrait:node-ed25519:"+nodeID)
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	notBefore := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	notAfter := time.Date(2045, 1, 1, 0, 0, 0, 0, time.UTC)

	nodeDNS := NodeMeshDNS(nodeID)
	tmpl := &x509.Certificate{
		SerialNumber: deterministicSerial(networkKey, "node:"+nodeID),
		Subject: pkix.Name{
			CommonName:   nodeDNS,
			Organization: []string{"Portrait"},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{nodeDNS, MeshCommonDNS, "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(newDeterministicReader(DeriveBytes(networkKey, "portrait:node-rng:"+nodeID)), tmpl, ca.X509Cert, pub, ca.PrivateKey)
	if err != nil {
		return nil, err
	}
	return buildDerivedCert(der, priv)
}

func NodeMeshDNS(nodeID string) string {
	return nodeID + "." + MeshCommonDNS
}

func buildDerivedCert(der []byte, priv ed25519.PrivateKey) (*DerivedCert, error) {
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes}))
	tlsCert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	return &DerivedCert{
		CertPEM:    certPEM,
		KeyPEM:     keyPEM,
		CertDER:    der,
		SHA256Hex:  hex.EncodeToString(sum[:]),
		TLSCert:    tlsCert,
		X509Cert:   parsed,
		PrivateKey: priv,
	}, nil
}

func NewMeshServerTLSConfig(networkKey []byte, nodeID string) (*tls.Config, error) {
	ca, err := DeriveNetworkCA(networkKey)
	if err != nil {
		return nil, err
	}
	nodeCert, err := DeriveNodeTLSCert(networkKey, nodeID)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.X509Cert)
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{nodeCert.TLSCert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}, nil
}

func NewMeshClientTLSConfig(networkKey []byte, localNodeID string) (*tls.Config, error) {
	ca, err := DeriveNetworkCA(networkKey)
	if err != nil {
		return nil, err
	}
	nodeCert, err := DeriveNodeTLSCert(networkKey, localNodeID)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.X509Cert)
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{nodeCert.TLSCert},
		RootCAs:      pool,
		ServerName:   MeshCommonDNS,
	}, nil
}

// IssueNodeIdentityCert signs the node's own Ed25519 public key with the
// network CA so TLS 1.3 mTLS proves both network membership and node identity
// in a single handshake.
func IssueNodeIdentityCert(networkKey []byte, id *NodeIdentity) (*DerivedCert, error) {
	if id == nil || len(id.PublicKey) != ed25519.PublicKeySize || len(id.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid node identity")
	}
	if NodeIDFromPublicKey(id.PublicKey) != id.NodeID {
		return nil, errors.New("node id does not match public key")
	}
	ca, err := DeriveNetworkCA(networkKey)
	if err != nil {
		return nil, err
	}
	notBefore := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	notAfter := time.Date(2045, 1, 1, 0, 0, 0, 0, time.UTC)
	nodeDNS := NodeMeshDNS(id.NodeID)
	tmpl := &x509.Certificate{
		SerialNumber: deterministicSerial(networkKey, "identity:"+id.NodeID),
		Subject: pkix.Name{
			CommonName:   nodeDNS,
			Organization: []string{"Portrait"},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{nodeDNS, MeshCommonDNS},
	}
	der, err := x509.CreateCertificate(
		newDeterministicReader(DeriveBytes(networkKey, "portrait:id-rng:"+id.NodeID)),
		tmpl,
		ca.X509Cert,
		id.PublicKey,
		ca.PrivateKey,
	)
	if err != nil {
		return nil, err
	}
	return buildDerivedCert(der, id.PrivateKey)
}

// PeerNodeIDFromCert extracts and verifies the Ed25519 NodeID bound to a
// verified Portrait peer certificate.
func PeerNodeIDFromCert(cert *x509.Certificate) (string, ed25519.PublicKey, error) {
	if cert == nil {
		return "", nil, errors.New("missing peer certificate")
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return "", nil, errors.New("peer certificate does not carry an ed25519 public key")
	}
	nodeID := NodeIDFromPublicKey(pub)
	if cert.Subject.CommonName != NodeMeshDNS(nodeID) {
		return "", nil, errors.New("peer certificate identity mismatch")
	}
	return nodeID, pub, nil
}

// PeerNodeIDFromTLS extracts the authenticated peer NodeID and Ed25519 public
// key from a completed TLS connection state.
func PeerNodeIDFromTLS(state tls.ConnectionState) (string, ed25519.PublicKey, error) {
	if len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return "", nil, errors.New("peer certificate was not verified")
	}
	return PeerNodeIDFromCert(state.VerifiedChains[0][0])
}

// NewIdentityTLSConfigs returns mutual-TLS 1.3 server and client configs bound
// to the node's Ed25519 identity and network CA for the given ALPN protocol.
func NewIdentityTLSConfigs(networkKey []byte, id *NodeIdentity, alpn string) (serverCfg, clientCfg *tls.Config, err error) {
	ca, err := DeriveNetworkCA(networkKey)
	if err != nil {
		return nil, nil, err
	}
	cert, err := IssueNodeIdentityCert(networkKey, id)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.X509Cert)

	verifyPeer := func(_ [][]byte, verifiedChains [][]*x509.Certificate) error {
		if len(verifiedChains) == 0 || len(verifiedChains[0]) == 0 {
			return errors.New("missing verified peer chain")
		}
		_, _, err := PeerNodeIDFromCert(verifiedChains[0][0])
		return err
	}

	var nextProtos []string
	if alpn != "" {
		nextProtos = []string{alpn}
	}
	serverCfg = &tls.Config{
		MinVersion:            tls.VersionTLS13,
		Certificates:          []tls.Certificate{cert.TLSCert},
		ClientCAs:             pool,
		ClientAuth:            tls.RequireAndVerifyClientCert,
		NextProtos:            nextProtos,
		VerifyPeerCertificate: verifyPeer,
	}
	clientCfg = &tls.Config{
		MinVersion:            tls.VersionTLS13,
		Certificates:          []tls.Certificate{cert.TLSCert},
		RootCAs:               pool,
		ServerName:            MeshCommonDNS,
		NextProtos:            nextProtos,
		VerifyPeerCertificate: verifyPeer,
	}
	return serverCfg, clientCfg, nil
}

func GeneratePassword(length int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	if length <= 0 {
		length = 16
	}
	raw := make([]byte, length)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for idx, val := range raw {
		out[idx] = alphabet[int(val)%len(alphabet)]
	}
	return string(out), nil
}

func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("password cannot be empty")
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", err
	}
	const (
		timeCost   uint32 = 1
		memoryCost uint32 = 64 * 1024
		threads    uint8  = 4
		keyLen     uint32 = 32
	)
	derived := argon2.IDKey([]byte(password), salt, timeCost, memoryCost, threads, keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		memoryCost,
		timeCost,
		threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(derived),
	), nil
}

func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var memoryCost, timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memoryCost, &timeCost, &threads); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, timeCost, memoryCost, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

type sessionClaims struct {
	Exp   int64  `json:"exp"`
	Nonce string `json:"n"`
	PwFP  string `json:"p"`
}

func passwordFingerprint(passwordHash string) string {
	sum := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(sum[:8])
}

func IssueSessionToken(networkKey []byte, passwordHash string, ttl time.Duration) (string, error) {
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	claims := sessionClaims{
		Exp:   time.Now().Add(ttl).Unix(),
		Nonce: base64.RawURLEncoding.EncodeToString(nonce),
		PwFP:  passwordFingerprint(passwordHash),
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sigKey := DeriveBytes(networkKey, "portrait:webui-session")
	mac := hmac.New(sha256.New, sigKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func VerifySessionToken(networkKey []byte, passwordHash, token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return false
	}
	sigKey := DeriveBytes(networkKey, "portrait:webui-session")
	mac := hmac.New(sha256.New, sigKey)
	mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	actualSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || subtle.ConstantTimeCompare(actualSig, expectedSig) != 1 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var claims sessionClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return false
	}
	if time.Now().Unix() > claims.Exp {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(claims.PwFP), []byte(passwordFingerprint(passwordHash))) == 1
}
