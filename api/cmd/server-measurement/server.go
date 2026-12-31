package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

const memoryLimit = "2G"

// server is one running build of the API, in a control group of its own that
// limits its memory and counts its processor time.
type server struct {
	address string
	group   string
	process *exec.Cmd
	log     bytes.Buffer
}

func startServer(binary string, core int, aws *standIn) (*server, error) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address := free.Addr().String()
	free.Close()
	_, port, _ := net.SplitHostPort(address)

	s := &server{address: address}
	// systemd-run and taskset each become the program they are given, so the
	// process started here is the API.
	s.process = exec.Command("systemd-run", "--user", "--scope", "--quiet",
		"--property=MemoryMax="+memoryLimit, "--property=MemorySwapMax=0",
		"taskset", "--cpu-list", strconv.Itoa(core), binary)
	for _, setting := range os.Environ() {
		if !strings.HasPrefix(setting, "AWS_") {
			s.process.Env = append(s.process.Env, setting)
		}
	}
	s.process.Env = append(s.process.Env,
		"PORT="+port, "TABLE_NAME=Skipli",
		"USER_POOL_ID="+workload.PoolID, "USER_POOL_CLIENT_ID="+workload.ClientID,
		"AWS_REGION=us-east-1", "AWS_CONFIG_FILE=/dev/null", "AWS_SHARED_CREDENTIALS_FILE=/dev/null",
		// As long as a role's session token, which every call carries.
		"AWS_ACCESS_KEY_ID=key", "AWS_SECRET_ACCESS_KEY=secret", "AWS_SESSION_TOKEN="+strings.Repeat("t", 800),
		"AWS_ENDPOINT_URL_DYNAMODB=https://"+aws.address,
		"HTTPS_PROXY="+aws.proxy, "SSL_CERT_FILE="+aws.certificate)
	s.process.Stdout, s.process.Stderr = &s.log, &s.log
	if err := s.process.Start(); err != nil {
		return nil, err
	}

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if conn, err := net.Dial("tcp", address); err == nil {
			conn.Close()
			raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", s.process.Process.Pid))
			if err != nil {
				s.stop()
				return nil, err
			}
			_, group, _ := strings.Cut(strings.TrimSpace(string(raw)), "::")
			s.group = filepath.Join("/sys/fs/cgroup", group)
			return s, nil
		}
	}
	s.stop()
	return nil, fmt.Errorf("the API did not start:\n%s", s.log.String())
}

func (s *server) stop() {
	s.process.Process.Kill()
	s.process.Wait()
}

func (s *server) processorTime() (time.Duration, error) {
	raw, err := os.ReadFile(filepath.Join(s.group, "cpu.stat"))
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(raw)) {
		if value, ok := strings.CutPrefix(line, "usage_usec "); ok {
			microseconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			return time.Duration(microseconds) * time.Microsecond, err
		}
	}
	return 0, fmt.Errorf("no usage_usec in %s/cpu.stat", s.group)
}

// peakMemory is in bytes.
func (s *server) peakMemory() (int64, error) {
	raw, err := os.ReadFile(filepath.Join(s.group, "memory.peak"))
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}

// coreTime is how long a processor core has been busy since the machine
// started, for any program.
func coreTime(core int) (time.Duration, error) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if fields[0] != fmt.Sprintf("cpu%d", core) {
			continue
		}
		var busy time.Duration
		for i, field := range fields[1:9] {
			if i == 3 || i == 4 { // idle, and idle while waiting for a disk
				continue
			}
			hundredths, err := strconv.Atoi(field)
			if err != nil {
				return 0, err
			}
			busy += time.Duration(hundredths) * 10 * time.Millisecond
		}
		return busy, nil
	}
	return 0, fmt.Errorf("there is no processor core %d", core)
}
