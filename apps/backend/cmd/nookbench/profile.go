package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"hash/crc32"
	"math/big"
	"net/netip"
	"os"
	"strings"
	"time"
)

const pairFile = "nook-pair.json"
const profileFile = "nook-device.bin"

type Device struct {
	SSID       string  `json:"ssid"`
	Password   string  `json:"password"`
	URL        string  `json:"url"`
	PressedLow bool    `json:"pressed_low"`
	Enabled    bool    `json:"bench_enabled"`
	Track      float64 `json:"track_mm"`
	Left       float64 `json:"left_mm"`
	Right      float64 `json:"right_mm"`
	LT         int     `json:"left_ticks"`
	RT         int     `json:"right_ticks"`
	LE         int     `json:"left_encoder"`
	RE         int     `json:"right_encoder"`
	LM         int     `json:"left_motor"`
	RM         int     `json:"right_motor"`
	Stop       int     `json:"stop_mm"`
	Token      string  `json:"token"`
	Cert       string  `json:"cert"`
}
type Pair struct {
	Device
	Key string `json:"server_key"`
}

func newPair() (Pair, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Pair{}, err
	}
	cert := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "nookbench.local"}, DNSNames: []string{"nookbench.local"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, &key.PublicKey, key)
	if err != nil {
		return Pair{}, err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Pair{}, err
	}
	var token [32]byte
	rand.Read(token[:])
	return Pair{Device: Device{Cert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), Token: hex.EncodeToString(token[:]), URL: "wss://PC_IP:9443/r1", Left: 48, Right: 48, Stop: 300, PressedLow: true, LE: 1, RE: 1, LM: 1, RM: 1}, Key: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}))}, nil
}
func (d Device) blob() ([]byte, error) {
	host := strings.TrimSuffix(strings.TrimPrefix(d.URL, "wss://"), ":9443/r1")
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || d.URL != "wss://"+host+":9443/r1" {
		return nil, errors.New("set url to wss://LAN_IP:9443/r1 (private IPv4)")
	}
	if len(d.SSID) < 1 || len(d.SSID) > 32 || len(d.Password) < 8 || len(d.Password) > 63 || strings.ContainsRune(d.SSID+d.Password, 0) {
		return nil, errors.New("check WPA2 SSID and password length")
	}
	if t, e := hex.DecodeString(d.Token); e != nil || len(t) != 32 || strings.ToLower(d.Token) != d.Token {
		return nil, errors.New("invalid token")
	}
	block, rest := pem.Decode([]byte(d.Cert))
	if block == nil || block.Type != "CERTIFICATE" || len(rest) > 0 || !strings.HasPrefix(d.Cert, "-----BEGIN CERTIFICATE-----") {
		return nil, errors.New("invalid server certificate")
	}
	for _, s := range []int{d.LE, d.RE, d.LM, d.RM} {
		if s != 1 && s != -1 {
			return nil, errors.New("motor and encoder signs must be +1 or -1")
		}
	}
	if d.Stop < 150 || d.Stop > 900 || d.Left < 35 || d.Left > 65 || d.Right < 35 || d.Right > 65 {
		return nil, errors.New("invalid wheel diameter or clearance")
	}
	if d.Enabled && (d.Track < 70 || d.Track > 200 || d.LT < 100 || d.LT > 50000 || d.RT < 100 || d.RT > 50000) {
		return nil, errors.New("calibrate track and both ticks before enabling")
	}
	raw, err := json.Marshal(d)
	if err != nil || len(raw) > 4084 {
		return nil, errors.New("invalid profile size")
	}
	b := bytes.Repeat([]byte{255}, 4096)
	copy(b, "NR1A")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(raw)))
	binary.LittleEndian.PutUint32(b[8:], crc32.ChecksumIEEE(raw))
	copy(b[12:], raw)
	return b, nil
}
func savePair() error {
	p, err := newPair()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(pairFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
func load() (Pair, tls.Certificate, []byte, error) {
	var p Pair
	var cert tls.Certificate
	b, err := os.ReadFile(pairFile)
	if err != nil {
		return p, cert, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if !json.Valid(b) || dec.Decode(&p) != nil {
		return p, cert, nil, errors.New("invalid nook-pair.json")
	}
	cert, err = tls.X509KeyPair([]byte(p.Cert), []byte(p.Key))
	if err != nil {
		return p, cert, nil, err
	}
	blob, err := p.Device.blob()
	return p, cert, blob, err
}
