package oauthflow

import (
	"net"
	"net/url"
	"strconv"
)

func ValidServiceURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}

func ValidIssuer(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && ValidServiceURL(raw) && u.RawQuery == "" && !u.ForceQuery
}

func CallbackURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errInvalidCallback
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 0 || port > 65535 || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.Path == "" {
		return nil, errInvalidCallback
	}
	return u, nil
}
