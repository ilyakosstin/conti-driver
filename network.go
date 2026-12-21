package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
)

var networkEnv = []string{
	"PUBLIC_HOST", "PUBLIC_SCHEME", "PANEL_PORT", "BETA_PORT", "PANEL_BIND_PORT",
	"BETA_BIND_PORT", "PREVIEW_BIND_PORT", "PREVIEW_PUBLIC_PORT", "PREVIEW_PUBLIC_SCHEME",
}

type publishedPort struct {
	Service       string `json:"service"`
	ContainerPort int    `json:"containerPort"`
	HostBind      string `json:"hostBind"`
	PublicURL     string `json:"publicUrl"`
}

func showNetwork(previewOnly bool) error {
	host := env("PUBLIC_HOST", "localhost")
	scheme := env("PUBLIC_SCHEME", "http")
	previewPort, previewScheme := "8444", scheme
	if ip := net.ParseIP(host); host == "localhost" || ip.IsLoopback() {
		previewPort, previewScheme = os.Getenv("PREVIEW_BIND_PORT"), "http"
	}
	previewPort = env("PREVIEW_PUBLIC_PORT", previewPort)
	previewScheme = env("PREVIEW_PUBLIC_SCHEME", previewScheme)

	ports := make([]publishedPort, 0, 3)
	for _, service := range []struct {
		name          string
		containerPort int
		bindPort      string
		publicPort    string
		scheme        string
	}{
		{"panel", 8080, os.Getenv("PANEL_BIND_PORT"), env("PANEL_PORT", "8080"), scheme},
		{"opencode", 8082, os.Getenv("BETA_BIND_PORT"), env("BETA_PORT", "8082"), scheme},
		{"preview", 3000, os.Getenv("PREVIEW_BIND_PORT"), previewPort, previewScheme},
	} {
		if service.bindPort == "" {
			continue
		}
		port, err := strconv.Atoi(service.publicPort)
		if err != nil || port < 1 || port > 65535 ||
			(service.scheme != "http" && service.scheme != "https") {
			return fmt.Errorf("invalid public scheme or port for %s", service.name)
		}
		address := url.URL{Scheme: service.scheme, Host: net.JoinHostPort(host, service.publicPort), Path: "/"}
		if previewOnly && service.name == "preview" {
			_, err := fmt.Println(address.String())
			return err
		}
		ports = append(ports, publishedPort{
			Service: service.name, ContainerPort: service.containerPort,
			HostBind: net.JoinHostPort("127.0.0.1", service.bindPort), PublicURL: address.String(),
		})
	}
	if previewOnly {
		return errors.New("no preview port configured")
	}

	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	addresses := make([]string, 0, len(interfaces))
	for _, addr := range interfaces {
		if network, ok := addr.(*net.IPNet); ok && network.IP.IsGlobalUnicast() {
			addresses = append(addresses, network.IP.String())
		}
	}
	report := struct {
		PublicHost         string          `json:"publicHost"`
		ContainerHostname  string          `json:"containerHostname"`
		ContainerAddresses []string        `json:"containerAddresses"`
		Ports              []publishedPort `json:"ports"`
	}{host, hostname, addresses, ports}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
