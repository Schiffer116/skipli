package main

import (
	"bytes"
	"errors"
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
	exited  chan struct{} // closed once the process has ended and log is complete
}

func startServer(binary string, core int, aws *standIn) (*server, error) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address := free.Addr().String()
	free.Close()
	return startServerAt(address, binary, core, aws)
}

// startServerAt fails when another program has taken the port in the meantime,
// as its answers would be measured instead.
func startServerAt(address, binary string, core int, aws *standIn) (*server, error) {
	_, port, _ := net.SplitHostPort(address)

	s := &server{address: address, exited: make(chan struct{})}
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
	go func() {
		s.process.Wait()
		close(s.exited)
	}()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		select {
		case <-s.exited:
			return nil, fmt.Errorf("the API ended while starting on port %s:\n%s", port, s.log.String())
		default:
		}
		if conn, err := net.Dial("tcp", address); err == nil {
			conn.Close()
			if own, err := listens(s.process.Process.Pid, port); err != nil || !own {
				s.stop()
				return nil, errors.Join(fmt.Errorf("another program answers on port %s, not the API:\n%s", port, s.log.String()), err)
			}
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
	<-s.exited
}

// listens tells whether a process itself has the port open for connections.
func listens(pid int, port string) (bool, error) {
	number, err := strconv.Atoi(port)
	if err != nil {
		return false, err
	}
	sockets := map[string]bool{}
	for _, table := range []string{"tcp", "tcp6"} {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/%s", pid, table))
		if errors.Is(err, os.ErrNotExist) { // no IPv6, or the process has ended
			continue
		}
		if err != nil {
			return false, err
		}
		for line := range strings.Lines(string(raw)) {
			// Local address, state (0A is listening) and inode, as in proc_pid_net(5).
			fields := strings.Fields(line)
			if len(fields) > 9 && strings.HasSuffix(fields[1], fmt.Sprintf(":%04X", number)) && fields[3] == "0A" {
				sockets["socket:["+fields[9]+"]"] = true
			}
		}
	}
	files, err := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if target, err := os.Readlink(file); err == nil && sockets[target] {
			return true, nil
		}
	}
	return false, nil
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
