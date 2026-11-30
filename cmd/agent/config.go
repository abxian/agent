package main

import (
	"crypto/x509"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"sigs.k8s.io/yaml"
)

type config struct {
	Server       string `json:"server"`
	ClientSecret string `json:"client_secret"`
	UUID         string `json:"uuid"`
	DisableShell bool   `json:"disable_shell,omitempty"`
	DisableNAT   bool   `json:"disable_nat,omitempty"`
	CAPEM        string `json:"ca_pem,omitempty"`

	roots *x509.CertPool
}

type taskFeatureGates struct {
	disableCommandExecute bool
	disableNat            bool
}

func readConfig(path string) (config, error) {
	var c config
	data, err := os.ReadFile(path)
	if err != nil {
		return c, errors.New("could not read the Agent configuration")
	}
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return c, errors.New("configuration must contain only the documented YAML fields")
	}
	host, rawPort, err := net.SplitHostPort(c.Server)
	port, portErr := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || portErr != nil || port == 0 || host == "" || strings.ContainsAny(host, "/ \\?#@\t\r\n") {
		return c, errors.New("server must be a hostname or IP address with a valid port")
	}
	if strings.TrimSpace(c.ClientSecret) == "" || strings.IndexFunc(c.ClientSecret, func(r rune) bool {
		return r < 33 || r > 126
	}) >= 0 {
		return c, errors.New("client_secret must be a nonempty printable ASCII credential")
	}
	id, err := uuid.Parse(c.UUID)
	if err != nil || id == uuid.Nil || id.String() != strings.ToLower(c.UUID) {
		return c, errors.New("uuid must be a nonzero UUID in hyphenated form")
	}
	c.UUID = id.String()
	if c.CAPEM != "" {
		c.roots, err = x509.SystemCertPool()
		if err != nil {
			return c, errors.New("could not open the OS certificate store")
		}
		if !c.roots.AppendCertsFromPEM([]byte(c.CAPEM)) {
			return c, errors.New("ca_pem must contain a PEM certificate")
		}
	}
	return c, nil
}
