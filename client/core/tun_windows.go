package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"rule-relay/internal/wire"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func runTun(ctx context.Context, config clientConfig, initial *wire.Snapshot) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("Windows administrator permission is required to start automatic routing")
	}
	if config.Relay.Address == "" {
		return errors.New("automatic routing requires a relay address")
	}
	if tunAdapterActive() {
		return errors.New("RuleRelay automatic routing is already active")
	}
	location, err := os.Executable()
	if err != nil {
		return err
	}
	engine := filepath.Join(filepath.Dir(location), "network-core", "mihomo.exe")
	for _, name := range []string{engine, filepath.Join(filepath.Dir(engine), "wintun.dll")} {
		if _, err := os.Stat(name); err != nil {
			return fmt.Errorf("network core file missing: %w", err)
		}
	}
	endpoint, err := parseTarget(config.Relay.Address)
	if err != nil {
		return err
	}
	lookup, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(lookup, "ip", endpoint.Host)
	if err != nil || len(addresses) == 0 {
		return fmt.Errorf("cannot resolve relay address %s", endpoint.Host)
	}
	exclusions := []string{"127.0.0.0/8", "::1/128"}
	for _, ip := range addresses {
		ip = ip.Unmap().WithZone("")
		exclusions = append(exclusions, netip.PrefixFrom(ip, ip.BitLen()).String())
	}
	dns, err := windowsDNS()
	if err != nil {
		return err
	}

	// Pin the selected relay IP before the TUN changes DNS and route lookup.
	// The configured hostname still identifies the TLS peer.
	bridge := tunBridgeConfig(config)
	var handler http.Handler
	var link *relayLink
	for _, ip := range addresses {
		bridge.Relay.dialAddress = target{Host: ip.Unmap().String(), Port: endpoint.Port}.String()
		handler, link, err = newClientHandler(bridge)
		if err != nil {
			return err
		}
		attempt, timeout := context.WithTimeout(lookup, 3*time.Second)
		connection, dialErr := link.dialer.DialContext(attempt, "tcp", link.dialAddress)
		timeout()
		if dialErr == nil {
			connection.Close()
			err = nil
			break
		}
		err = dialErr
	}
	if err != nil {
		return fmt.Errorf("relay TLS connection failed: %w", err)
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	proxy := newLive(handler)
	server := newHTTPServer(listener.Addr().String(), proxy)
	defer server.Close()
	bridgeErrors := make(chan error, 1)
	go func() { bridgeErrors <- server.Serve(listener) }()
	var control, secret string
	return withTun(ctx, engine, func(controller, key string) map[string]any {
		control, secret = controller, key
		return tunConfig(config, listener.Addr().(*net.TCPAddr).Port, controller, key, exclusions, dns)
	}, func(kernelDone <-chan struct{}) error {
		log.Printf("TUN listening on %s", tunDevice)
		syncCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		defer func() { stop(); <-done }()
		config.Relay.dialAddress = bridge.Relay.dialAddress
		go func() {
			defer close(done)
			link.runUpdates(syncCtx, config, proxy, func(next clientConfig) error {
				profile := tunConfig(next, listener.Addr().(*net.TCPAddr).Port, control, secret, exclusions, dns)
				profile["tun"].(map[string]any)["enable"] = true
				return updateTun(syncCtx, control, secret, profile, kernelDone)
			}, initial)
		}()
		select {
		case <-ctx.Done():
			return nil
		case <-kernelDone:
			return errors.New("TUN network core exited")
		case err := <-bridgeErrors:
			return fmt.Errorf("TUN proxy stopped: %w", err)
		}
	})
}

func withTun(ctx context.Context, engine string, settings func(string, string) map[string]any, ready func(<-chan struct{}) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	mutexName, err := windows.UTF16PtrFromString(`Local\RuleRelay-Automatic-Routing`)
	if err != nil {
		return err
	}
	mutex, err := windows.CreateMutex(nil, false, mutexName)
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return errors.New("another RuleRelay process is starting or using automatic routing")
	}
	if err != nil {
		return err
	}
	directory, err := protectedTunDirectory()
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	control, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	controller := control.Addr().String()
	control.Close()
	var secret [32]byte
	rand.Read(secret[:])
	key := hex.EncodeToString(secret[:])
	planned := settings(controller, key)
	tunSettings := planned["tun"].(map[string]any)
	contents, err := json.Marshal(planned)
	if err != nil {
		return err
	}
	configuration := filepath.Join(directory, "config.yaml")
	if err := os.WriteFile(configuration, contents, 0600); err != nil {
		return err
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}
	command := exec.Command(engine, "-d", directory, "-f", configuration)
	command.Dir = filepath.Dir(engine)
	command.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name := strings.ToUpper(strings.SplitN(entry, "=", 2)[0])
		return strings.HasPrefix(name, "CLASH_") || strings.HasPrefix(name, "MIHOMO_") || strings.HasPrefix(name, "RULE_RELAY_")
	})
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	command.Stdout, command.Stderr = os.Stderr, os.Stderr
	if err := command.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { command.Wait(); close(done) }()
	defer func() {
		windows.TerminateJobObject(job, 0)
		command.Process.Kill()
		<-done
	}()
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(command.Process.Pid))
	if err != nil {
		return err
	}
	err = windows.AssignProcessToJobObject(job, process)
	windows.CloseHandle(process)
	if err != nil {
		return fmt.Errorf("cannot supervise the TUN network core: %w", err)
	}

	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	request := func(method, path string, body []byte, status int) bool {
		req, err := http.NewRequest(method, "http://"+controller+path, bytes.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			return false
		}
		response.Body.Close()
		return response.StatusCode == status
	}
	startup, cancel := context.WithTimeout(ctx, 12*time.Second)
	err = waitForTun(startup, done, func() bool { return request(http.MethodGet, "/version", nil, http.StatusOK) })
	cancel()
	if err != nil {
		return fmt.Errorf("TUN network core did not start: %w", err)
	}
	// Disable TUN through the local API before stopping the process so it can restore DNS and routes.
	defer func() {
		client.Timeout = 2 * time.Second
		if !request(http.MethodPatch, "/configs", []byte(`{"tun":{"enable":false}}`), http.StatusNoContent) {
			log.Print("TUN stop was not acknowledged; stopping the network core")
		}
	}()
	tunSettings["enable"] = true
	active, _ := json.Marshal(planned)
	payload, _ := json.Marshal(map[string]string{"payload": string(active)})
	client.Timeout = 10 * time.Second
	if !request(http.MethodPut, "/configs?force=true", payload, http.StatusNoContent) {
		return errors.New("TUN configuration was rejected by the network core")
	}
	client.Timeout = 2 * time.Second
	effective, err := readEffectiveTunConfig(client, controller, key)
	if err != nil {
		return fmt.Errorf("cannot read effective TUN configuration: %w", err)
	}
	if !effective.Enable || effective.Device != tunDevice || len(effective.Inet4Address) == 0 {
		return fmt.Errorf("network core did not enable the expected TUN adapter: device=%q, enabled=%t, IPv4=%v",
			effective.Device, effective.Enable, effective.Inet4Address)
	}
	log.Printf("TUN effective IPv4 addresses: %v", effective.Inet4Address)
	adapterStartup, cancelAdapter := context.WithTimeout(ctx, 20*time.Second)
	defer cancelAdapter()
	if err := waitForTun(adapterStartup, done, func() bool { return tunReady(effective.Inet4Address) }); err != nil {
		_, observed := tunAdapterIPv4()
		return fmt.Errorf("Windows TUN adapter was not established: expected IPv4 %v, observed %v: %w",
			effective.Inet4Address, observed, err)
	}
	return ready(done)
}

type effectiveTunConfig struct {
	Enable       bool           `json:"enable"`
	Device       string         `json:"device"`
	Inet4Address []netip.Prefix `json:"inet4-address"`
}

func readEffectiveTunConfig(client *http.Client, controller, key string) (effectiveTunConfig, error) {
	var config struct {
		Tun effectiveTunConfig `json:"tun"`
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+controller+"/configs", nil)
	if err != nil {
		return config.Tun, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := client.Do(req)
	if err != nil {
		return config.Tun, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return config.Tun, fmt.Errorf("controller returned HTTP %d", response.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&config)
	return config.Tun, err
}

func protectedTunDirectory() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)")
	if err != nil {
		return "", err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var suffix [16]byte
	rand.Read(suffix[:])
	directory := filepath.Join(base, "RuleRelay-TUN-"+hex.EncodeToString(suffix[:]))
	path, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		return "", err
	}
	if err := windows.CreateDirectory(path, &attributes); err != nil {
		return "", fmt.Errorf("cannot create protected TUN workspace: %w", err)
	}
	return directory, nil
}

func waitForTun(ctx context.Context, done <-chan struct{}, check func() bool) error {
	tick := time.NewTicker(125 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errors.New("network core exited")
		case <-tick.C:
			if check() {
				return nil
			}
		}
	}
}

func tunAdapterActive() bool {
	iface, err := net.InterfaceByName(tunDevice)
	return err == nil && iface.Flags&net.FlagUp != 0
}

func tunAdapterIPv4() (bool, []netip.Prefix) {
	iface, err := net.InterfaceByName(tunDevice)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return false, nil
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return true, nil
	}
	var prefixes []netip.Prefix
	for _, address := range addresses {
		if prefix, err := netip.ParsePrefix(address.String()); err == nil && prefix.Addr().Is4() {
			prefixes = append(prefixes, prefix)
		}
	}
	return true, prefixes
}

func tunReady(expected []netip.Prefix) bool {
	active, observed := tunAdapterIPv4()
	return active && hasExpectedTunAddresses(expected, observed)
}

func hasExpectedTunAddresses(expected, observed []netip.Prefix) bool {
	if len(expected) == 0 {
		return false
	}
	for _, prefix := range expected {
		if !prefix.Addr().Is4() || !slices.Contains(observed, prefix) {
			return false
		}
	}
	return true
}

func windowsDNS() ([]string, error) {
	length := uint32(15000)
	for attempts := 0; attempts < 3; attempts++ {
		buffer := make([]byte, length)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_UNICAST)
		if err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &length); err != nil {
			if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
				continue
			}
			return nil, fmt.Errorf("cannot read Windows DNS configuration: %w", err)
		}
		var addresses []string
		for adapter := first; adapter != nil; adapter = adapter.Next {
			if adapter.OperStatus != windows.IfOperStatusUp || windows.UTF16PtrToString(adapter.FriendlyName) == tunDevice {
				continue
			}
			for server := adapter.FirstDnsServerAddress; server != nil; server = server.Next {
				address, ok := netip.AddrFromSlice(server.Address.IP())
				if !ok || !address.IsGlobalUnicast() {
					continue
				}
				if ip := address.Unmap().String(); !slices.Contains(addresses, ip) {
					addresses = append(addresses, ip)
				}
			}
		}
		if len(addresses) == 0 {
			return []string{"system"}, nil
		}
		return addresses, nil
	}
	return nil, errors.New("Windows DNS configuration changed during startup")
}

func updateTun(ctx context.Context, controller, key string, profile map[string]any, done <-chan struct{}) error {
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	if err := applyProfile(ctx, client, controller, key, profile); err != nil {
		return err
	}
	effective, err := readEffectiveTunConfig(client, controller, key)
	if err != nil {
		return err
	}
	if !effective.Enable || effective.Device != tunDevice || len(effective.Inet4Address) == 0 {
		return errors.New("网络内核未应用网卡设置")
	}
	return waitForTun(ctx, done, func() bool { return tunReady(effective.Inet4Address) })
}

func applyProfile(ctx context.Context, client *http.Client, controller, key string, profile map[string]any) error {
	b, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]string{"payload": string(b)})
	req, err := http.NewRequestWithContext(ctx, "PUT", "http://"+controller+"/configs?force=true", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		return fmt.Errorf("网络内核返回 HTTP %d", res.StatusCode)
	}
	return nil
}
