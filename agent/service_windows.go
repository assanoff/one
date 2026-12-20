// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/assanoff/one/config"
)

// startWait is how long Install waits for the service to run.
const startWait = 30 * time.Second

// Install makes the agent a Windows service that starts with the machine
// and again a minute after it fails, registers it as a source of the
// Windows journal, starts it and waits until it runs. account is the
// service's account; "" is LocalSystem. It takes an administrator.
//
// A service that does not run within startWait is left installed, and the
// error says why it stopped: its events in the journal and the tail of
// agent.log in dir.
func Install(exe, dir, account string) error {
	m, err := mgr.Connect()
	if err != nil {
		return adminHint(err)
	}
	defer m.Disconnect() //nolint:errcheck // closing a handle
	if s, err := m.OpenService(ServiceName); err == nil {
		_ = s.Close()
		return fmt.Errorf("служба %s уже есть: one agent uninstall, затем install", ServiceName)
	}
	_ = eventlog.Remove(ServiceName) // left by a service removed by hand
	if err := eventlog.InstallAsEventCreate(ServiceName, eventlog.Error|eventlog.Warning|eventlog.Info); err != nil {
		return fmt.Errorf("источник журнала Windows %s: %w", ServiceName, adminHint(err))
	}
	s, err := m.CreateService(ServiceName, exe, mgr.Config{
		DisplayName:      "one agent",
		Description:      "one agent: данные, выгрузки и кластер 1С по HTTPS для one и ИИ-агентов",
		StartType:        mgr.StartAutomatic,
		ServiceStartName: account,
	}, "agent", "serve", "--dir", dir)
	if err != nil {
		_ = eventlog.Remove(ServiceName)
		return adminHint(err)
	}
	defer s.Close() //nolint:errcheck // closing a handle
	restart := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: time.Minute}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{restart, restart, restart}, 24*3600); err != nil {
		return err
	}
	// The journal keeps seconds: an event of this start is not before it.
	started := time.Now().Truncate(time.Second)
	if err := s.Start(); err != nil {
		return startFailed(err, started, dir)
	}
	return startFailed(waitRunning(s.Query, startWait, 500*time.Millisecond), started, dir)
}

// waitRunning polls the state of a service just started until it runs, as
// long as wait. A service that stopped, or still starts after wait, has
// failed to start.
func waitRunning(query func() (svc.Status, error), wait, every time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		st, err := query()
		if err != nil {
			return err
		}
		switch {
		case st.State == svc.Running:
			return nil
		case st.State == svc.Stopped:
			code := st.Win32ExitCode
			if code == uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR) {
				code = st.ServiceSpecificExitCode
			}
			return fmt.Errorf("служба остановилась, не запустившись (код выхода %d)", code)
		case time.Now().After(deadline):
			return fmt.Errorf("служба не перешла в состояние «работает» за %s (%s)", wait, stateName(st.State))
		}
		time.Sleep(every)
	}
}

// startFailed is the error of a service that did not run, with what it
// said about it: its events since started and the tail of its log.
func startFailed(err error, started time.Time, dir string) error {
	if err == nil {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "служба %s установлена, но не работает: %v", ServiceName, err)
	events, jerr := journal(ServiceName, started)
	switch {
	case jerr != nil:
		fmt.Fprintf(&b, "\n  журнал Windows не прочитан: %v", jerr)
	case len(events) == 0:
		fmt.Fprintf(&b, "\n  в журнале Windows (Приложение, источник %s) событий этого запуска нет", ServiceName)
	default:
		fmt.Fprintf(&b, "\n  журнал Windows (Приложение, источник %s):", ServiceName)
		for _, e := range events {
			b.WriteString("\n    " + strings.ReplaceAll(e, "\n", "\n    "))
		}
	}
	log := filepath.Join(dir, "agent.log")
	if tail, terr := tailLines(log, 15); terr != nil {
		fmt.Fprintf(&b, "\n  %s не прочитан: %v", log, terr)
	} else if len(tail) > 0 {
		fmt.Fprintf(&b, "\n  конец %s:", log)
		for _, l := range tail {
			b.WriteString("\n    " + l)
		}
	}
	fmt.Fprintf(&b, "\nИсправьте и запустите: Start-Service %s; или удалите: one agent uninstall", ServiceName)
	return errors.New(b.String())
}

// tailLines are the last n lines of a file.
func tailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read only
	const most = 8 << 10
	if st, err := f.Stat(); err == nil && st.Size() > most {
		if _, err := f.Seek(-most, io.SeekEnd); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	return lines[max(0, len(lines)-n):], nil
}

// The Windows Event Log API: wevtutil prints in the console's code page,
// which may not have the letters of a message.
var (
	wevtapi   = windows.NewLazySystemDLL("wevtapi.dll")
	evtQuery  = wevtapi.NewProc("EvtQuery")
	evtNext   = wevtapi.NewProc("EvtNext")
	evtRender = wevtapi.NewProc("EvtRender")
	evtClose  = wevtapi.NewProc("EvtClose")
)

const (
	evtQueryChannelPath = 0x1
	evtRenderEventXML   = 1
)

// journal is what source wrote to the Application journal since a time,
// oldest first, an event a line: its time, its level and its message.
func journal(source string, since time.Time) ([]string, error) {
	if err := wevtapi.Load(); err != nil {
		return nil, err
	}
	q := fmt.Sprintf("*[System[Provider[@Name='%s'] and TimeCreated[@SystemTime>='%s']]]",
		source, since.UTC().Format("2006-01-02T15:04:05.000Z"))
	path, err := windows.UTF16PtrFromString("Application")
	if err != nil {
		return nil, err
	}
	query, err := windows.UTF16PtrFromString(q)
	if err != nil {
		return nil, err
	}
	h, _, err := evtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(query)), evtQueryChannelPath)
	if h == 0 {
		return nil, err
	}
	defer evtClose.Call(h) //nolint:errcheck // closing a handle
	var out []string
	for {
		var ev uintptr
		var n uint32
		ok, _, err := evtNext.Call(h, 1, uintptr(unsafe.Pointer(&ev)), 5000, 0, uintptr(unsafe.Pointer(&n)))
		if ok == 0 {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				return out, nil
			}
			return out, err
		}
		x, err := renderEvent(ev)
		_, _, _ = evtClose.Call(ev)
		if err != nil {
			return out, err
		}
		if line := eventLine(x); line != "" {
			out = append(out, line)
		}
	}
}

// renderEvent is the XML of an event.
func renderEvent(ev uintptr) (string, error) {
	var used, props uint32
	_, _, err := evtRender.Call(0, ev, evtRenderEventXML, 0, 0,
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if used == 0 {
		return "", err
	}
	buf := make([]uint16, used/2+1)
	ok, _, err := evtRender.Call(0, ev, evtRenderEventXML, uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if ok == 0 {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

// eventLine is an event of the journal as a line: "<time> <level>: <message>".
func eventLine(x string) string {
	var ev struct {
		System struct {
			Level       int `xml:"Level"`
			TimeCreated struct {
				SystemTime string `xml:"SystemTime,attr"`
			} `xml:"TimeCreated"`
		} `xml:"System"`
		Data []string `xml:"EventData>Data"`
	}
	if xml.Unmarshal([]byte(x), &ev) != nil {
		return ""
	}
	at := ev.System.TimeCreated.SystemTime
	if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = t.Local().Format("2006-01-02 15:04:05")
	}
	level := map[int]string{1: "критическая ошибка", 2: "ошибка", 3: "предупреждение"}[ev.System.Level]
	if level == "" {
		level = "сведения"
	}
	return fmt.Sprintf("%s %s: %s", at, level, strings.Join(ev.Data, " "))
}

// Uninstall stops the service and removes it and its source of the journal.
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return adminHint(err)
	}
	defer m.Disconnect() //nolint:errcheck // closing a handle
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("службы %s нет: %w", ServiceName, adminHint(err))
	}
	defer s.Close() //nolint:errcheck // closing a handle
	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil {
			return err
		}
		for range 30 {
			if st, err := s.Query(); err != nil || st.State == svc.Stopped {
				break
			}
			time.Sleep(time.Second)
		}
	}
	if err := s.Delete(); err != nil {
		return adminHint(err)
	}
	if err := eventlog.Remove(ServiceName); err != nil && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return fmt.Errorf("служба удалена, источник журнала %s – нет: %w", ServiceName, adminHint(err))
	}
	return nil
}

// ServiceState says whether the service is there and runs. It asks for no
// more than to read the state: any user may.
func ServiceState() string {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "неизвестно: " + err.Error()
	}
	defer windows.CloseServiceHandle(m) //nolint:errcheck // closing a handle
	name, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return err.Error()
	}
	h, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return "не установлена"
	}
	if err != nil {
		return "неизвестно: " + err.Error()
	}
	defer windows.CloseServiceHandle(h) //nolint:errcheck // closing a handle
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &st); err != nil {
		return "неизвестно: " + err.Error()
	}
	return stateName(svc.State(st.CurrentState))
}

func stateName(s svc.State) string {
	switch s {
	case svc.Running:
		return "работает"
	case svc.Stopped:
		return "остановлена"
	case svc.StartPending:
		return "запускается"
	case svc.StopPending:
		return "останавливается"
	}
	return fmt.Sprintf("состояние %d", s)
}

func adminHint(err error) error {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return config.Refused("%v – службы ставит и удаляет администратор: PowerShell «от имени администратора»", err)
	}
	return err
}

// RunAsService runs serve under the service manager, if the process is a
// service: then it reports true when the service stops. serve calls ready
// once it takes requests: only then does the service run, so that a start
// that failed never looks like one that worked. The start, the stop and an
// error go to the Windows journal, which an administrator reads even when
// agent.log could not be written.
func RunAsService(serve func(ctx context.Context, ready func(addr string)) error) (bool, error) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false, err
	}
	h := &handler{serve: serve}
	if l, err := eventlog.Open(ServiceName); err == nil {
		defer l.Close() //nolint:errcheck // closing a handle
		h.journal = l
	}
	return true, svc.Run(ServiceName, h)
}

// The event IDs the service writes to the journal.
const (
	eventStarted = 1
	eventStopped = 2
	eventFailed  = 3
)

// journalWriter is the Windows journal as the service writes to it.
type journalWriter interface {
	Info(eid uint32, msg string) error
	Error(eid uint32, msg string) error
}

type handler struct {
	serve   func(ctx context.Context, ready func(addr string)) error
	journal journalWriter // nil: no source of the journal (installed by hand)
}

func (h *handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	status <- svc.Status{State: svc.StartPending, WaitHint: uint32(startWait / time.Millisecond)}
	done := make(chan error, 1)
	ready := make(chan string, 1)
	var once sync.Once
	go func() {
		done <- h.serve(ctx, func(addr string) {
			once.Do(func() { ready <- addr })
		})
	}()
	running := false
	for {
		select {
		case addr := <-ready:
			running = true
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			h.write(false, eventStarted, "one agent работает: "+addr)
		case err := <-done:
			switch {
			case err == nil:
				h.write(false, eventStopped, "one agent остановлен")
				return false, 0
			case running:
				h.write(true, eventFailed, "one agent остановлен с ошибкой: "+err.Error())
			default:
				h.write(true, eventFailed, "one agent не запустился: "+err.Error())
			}
			return true, 1
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel() // serve returns: done
			}
		}
	}
}

// write puts a message into the journal, if there is one to write to.
func (h *handler) write(isErr bool, eid uint32, msg string) {
	if h.journal == nil {
		return
	}
	if isErr {
		_ = h.journal.Error(eid, msg)
		return
	}
	_ = h.journal.Info(eid, msg)
}
