package util

import (
	"time"

	"github.com/webappsgo/wthr/src/ssl"
)

// SSL certificate declarations remain available through util for compatibility.
type CertOwner = ssl.CertOwner
type CertLocation = ssl.CertLocation
type SSLManager = ssl.SSLManager

const (
	CertOwnerSystem = ssl.CertOwnerSystem
	CertOwnerApp    = ssl.CertOwnerApp
	CertOwnerUser   = ssl.CertOwnerUser
)

func CertDirName(fqdn string) string       { return ssl.CertDirName(fqdn) }
func AppCertDir(dir, fqdn string) string   { return ssl.AppCertDir(dir, fqdn) }
func LocalCertDir(dir, fqdn string) string { return ssl.LocalCertDir(dir, fqdn) }
func FindCertificate(dir, fqdn string, now time.Time) (*CertLocation, []string) {
	return ssl.FindCertificate(dir, fqdn, now)
}
func ParseTLSMinVersion(value string) uint16 { return ssl.ParseTLSMinVersion(value) }
func NewSSLManager(dir string) *SSLManager   { return ssl.NewSSLManager(dir) }
