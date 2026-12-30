// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cluster

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/com"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// comAdmin is the administration through the COM connector: ConnectAgent
// for all but the settings of a base, which a working process keeps. Every
// object it takes is kept in held until Close.
type comAdmin struct {
	o         Options
	password  string // of the cluster's administrator
	connector *ole.IDispatch
	agent     *ole.IDispatch
	cluster   *ole.IDispatch
	sessions  map[string]*ole.IDispatch // the ones read, by Session.ID
	held      []*ole.IDispatch
}

// dial opens the administration of the cluster o names, on this thread.
func dial(o Options) (Admin, error) {
	password, err := o.Password()
	if err != nil {
		return nil, err
	}
	if err := com.Init(); err != nil {
		return nil, fmt.Errorf("CoInitializeEx: %w", err)
	}
	a := &comAdmin{o: o, password: password}
	if err := a.open(); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

// Close releases the objects, the last one first: with them the
// connections to the server end.
func (a *comAdmin) Close() {
	for _, d := range slices.Backward(a.held) {
		d.Release()
	}
	a.held = nil
	ole.CoUninitialize()
}

func (a *comAdmin) hold(d *ole.IDispatch) *ole.IDispatch {
	a.held = append(a.held, d)
	return d
}

func (a *comAdmin) open() error {
	connector, err := com.Connector()
	if err != nil {
		return err
	}
	a.connector = a.hold(connector)
	if a.agent, err = a.connect("ConnectAgent", a.o.Agent); err != nil {
		return fmt.Errorf("агент сервера 1С %s: %w", a.o.Agent, err)
	}
	clusters, err := a.list(a.agent, "GetClusters")
	if err != nil {
		return err
	}
	names := make([]string, len(clusters))
	for i, c := range clusters {
		p := props{get: getter(c)}
		names[i] = p.str("ClusterName")
		if p.err != nil {
			return p.err
		}
	}
	i, err := pickCluster(a.o, names)
	if err != nil {
		return err
	}
	a.cluster = clusters[i]
	// Without an administrator in the cluster the empty name passes, and
	// it takes the call all the same.
	if err := a.do(a.agent, "Authenticate", a.cluster, a.o.User, a.password); err != nil {
		return fmt.Errorf("администратор кластера %s (cluster.user): %w", cmp.Or(a.o.User, "не задан"), err)
	}
	return nil
}

// pickCluster is the index in names of the cluster o names, else of the
// only one.
func pickCluster(o Options, names []string) (int, error) {
	have := strings.Join(names, ", ")
	if o.Cluster != "" {
		i := slices.IndexFunc(names, func(n string) bool {
			return strings.EqualFold(n, o.Cluster)
		})
		if i < 0 {
			return 0, config.NotFound("на %s нет кластера %s (есть: %s)", o.Agent, o.Cluster, have)
		}
		return i, nil
	}
	switch len(names) {
	case 0:
		return 0, config.NotFound("на %s нет ни одного кластера", o.Agent)
	case 1:
		return 0, nil
	}
	return 0, config.Refused("на %s кластеров %d (%s): укажите нужный в cluster.name", o.Agent, len(names), have)
}

// connect opens a connection to the server with the connector's method. The
// connector talks only to a server of its own version, so an error names it.
func (a *comAdmin) connect(method, addr string) (*ole.IDispatch, error) {
	v, err := com.Call(a.connector, method, "tcp://"+addr)
	if err != nil {
		if e, ok := errors.AsType[*com.Error](err); ok {
			err = errors.New(serverError(e.Text()))
		}
		return nil, fmt.Errorf("%w (версия COM-коннектора %s, сервер должен быть той же версии)",
			err, platform.ConnectorVersion(platform.Connector(com.ProgID)))
	}
	d, err := com.Object(v, method)
	if err != nil {
		return nil, err
	}
	return a.hold(d), nil
}

// serverError is what a message of the platform's network layer says, of
// "server_addr=... descr=<what> ;\n<the same of another address> line=1068
// file=src\...": without the address, already named, and the place in its
// sources.
func serverError(s string) string {
	if _, rest, ok := strings.Cut(s, "descr="); ok {
		s = rest
	}
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if i := strings.LastIndex(s, " line="); i >= 0 {
		s = s[:i]
	}
	return strings.TrimRight(s, " ;\r")
}

// do calls a method that gives nothing back.
func (a *comAdmin) do(d *ole.IDispatch, method string, args ...any) error {
	v, err := com.Call(d, method, args...)
	if err != nil {
		return err
	}
	return v.Clear()
}

// list calls a method that gives an array of objects.
func (a *comAdmin) list(d *ole.IDispatch, method string, args ...any) ([]*ole.IDispatch, error) {
	v, err := com.Call(d, method, args...)
	if err != nil {
		return nil, err
	}
	defer v.Clear() //nolint:errcheck // releasing the array
	arr := v.ToArray()
	if arr == nil {
		return nil, fmt.Errorf("%s: получено %v, а не массив", method, v.VT)
	}
	var out []*ole.IDispatch
	for _, x := range arr.ToValueArray() {
		d, ok := x.(*ole.IDispatch)
		if !ok || d == nil {
			return nil, fmt.Errorf("%s: в массиве %T, а не объект", method, x)
		}
		d.AddRef() // the array's own goes with it
		out = append(out, a.hold(d))
	}
	return out, nil
}

// infobase is the agent's object of the base named name.
func (a *comAdmin) infobase(name string) (*ole.IDispatch, error) {
	bases, err := a.list(a.agent, "GetInfoBases", a.cluster)
	if err != nil {
		return nil, err
	}
	return named(bases, name)
}

func named(bases []*ole.IDispatch, name string) (*ole.IDispatch, error) {
	for _, b := range bases {
		p := props{get: getter(b)}
		if n := p.str("Name"); p.err != nil {
			return nil, p.err
		} else if strings.EqualFold(n, name) {
			return b, nil
		}
	}
	return nil, config.NotFound("в кластере нет базы %s", name)
}

func (a *comAdmin) Infobases() ([]string, error) {
	bases, err := a.list(a.agent, "GetInfoBases", a.cluster)
	if err != nil {
		return nil, err
	}
	return read(bases, func(p *props) string { return p.str("Name") })
}

// ofBase lists what all lists in the cluster and one in an infobase.
func (a *comAdmin) ofBase(infobase, all, one string) ([]*ole.IDispatch, error) {
	if infobase == "" {
		return a.list(a.agent, all, a.cluster)
	}
	ib, err := a.infobase(infobase)
	if err != nil {
		return nil, err
	}
	return a.list(a.agent, one, a.cluster, ib)
}

func (a *comAdmin) Sessions(infobase string) ([]Session, error) {
	objects, err := a.ofBase(infobase, "GetSessions", "GetInfoBaseSessions")
	if err != nil {
		return nil, err
	}
	ss, err := read(objects, readSession)
	if err != nil {
		return nil, err
	}
	a.sessions = map[string]*ole.IDispatch{}
	for i, s := range ss {
		a.sessions[s.ID] = objects[i]
	}
	return ss, nil
}

func (a *comAdmin) Connections(infobase string) ([]Connection, error) {
	objects, err := a.ofBase(infobase, "GetConnections", "GetInfoBaseConnections")
	if err != nil {
		return nil, err
	}
	return read(objects, readConnection)
}

func (a *comAdmin) Processes() ([]Process, error) {
	objects, err := a.list(a.agent, "GetWorkingProcesses", a.cluster)
	if err != nil {
		return nil, err
	}
	return read(objects, readProcess)
}

func (a *comAdmin) End(s Session, message string) error {
	d, ok := a.sessions[s.ID]
	if !ok {
		return fmt.Errorf("сеанс %s не прочитан", s.ID)
	}
	return a.do(a.agent, "TerminateSession", a.cluster, d, message)
}

// process connects to a working process of the cluster as the user u of the
// base: any that runs, they all know the settings of every base.
func (a *comAdmin) process(u Auth) (*ole.IDispatch, error) {
	ps, err := a.Processes()
	if err != nil {
		return nil, err
	}
	var failed []error
	for _, p := range ps {
		if !p.Running {
			continue
		}
		wp, err := a.connect("ConnectWorkingProcess", p.ID)
		if err != nil {
			failed = append(failed, fmt.Errorf("рабочий процесс %s: %w", p.ID, err))
			continue
		}
		if a.o.User != "" {
			if err := a.do(wp, "AuthenticateAdmin", a.o.User, a.password); err != nil {
				return nil, fmt.Errorf("администратор кластера %s: %w", a.o.User, err)
			}
		}
		return wp, a.do(wp, "AddAuthentication", u.User, u.Password)
	}
	if len(failed) == 0 {
		return nil, errors.New("в кластере нет запущенного рабочего процесса: у него настройки базы")
	}
	return nil, errors.Join(failed...)
}

// settings is the working process and its object of the infobase, read as
// the user u. To a stranger the server gives the object all the same, with
// every setting empty and the name of the DBMS too: an unlocked base, had
// it been believed.
func (a *comAdmin) settings(infobase string, u Auth) (wp, ib *ole.IDispatch, info *Infobase, err error) {
	if wp, err = a.process(u); err != nil {
		return nil, nil, nil, err
	}
	bases, err := a.list(wp, "GetInfoBases")
	if err != nil {
		return nil, nil, nil, err
	}
	if ib, err = named(bases, infobase); err != nil {
		return nil, nil, nil, err
	}
	p := &props{get: getter(ib)}
	if dbms := p.str("DBMS"); dbms == "" && p.err == nil {
		return nil, nil, nil, fmt.Errorf("настройки базы %s в кластере не открылись пользователю %q: "+
			"имя или пароль неверны либо нет права администрирования", infobase, u.User)
	}
	info = readInfobase(p)
	return wp, ib, info, p.err
}

func (a *comAdmin) Info(infobase string, u Auth) (*Infobase, error) {
	_, _, info, err := a.settings(infobase, u)
	return info, err
}

func (a *comAdmin) Change(infobase string, u Auth, set func(*Infobase)) error {
	wp, ib, info, err := a.settings(infobase, u)
	if err != nil {
		return err
	}
	set(info)
	for _, p := range []struct {
		name  string
		value any
	}{
		{"SessionsDenied", info.SessionsDeny},
		{"ScheduledJobsDenied", info.JobsDeny},
		{"DeniedFrom", dateOf(info.From)},
		{"DeniedTo", dateOf(info.To)},
		{"DeniedMessage", info.Message},
		{"PermissionCode", info.Code},
	} {
		if err := com.Put(ib, p.name, p.value); err != nil {
			return err
		}
	}
	return a.do(wp, "UpdateInfoBase", ib)
}

// dateOf is t as COM passes a date: days since 1899-12-30, in the local
// time 1C keeps. The zero time is 1C's empty date, 0100-01-01.
func dateOf(t time.Time) *ole.VARIANT {
	day := -657434.0
	if !t.IsZero() {
		wall := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
		day = wall.Sub(time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)).Hours() / 24
	}
	v := ole.NewVariant(ole.VT_DATE, int64(math.Float64bits(day))) //nolint:gosec // G115: the bits, as they are
	return &v
}

// props reads the properties of one object into Go; the first failure
// stays in err, and what is read after it is empty.
type props struct {
	get func(name string) (any, error)
	err error
}

// getter reads the properties of d, "infoBase.Name" through the object
// between; one that is not there gives nil.
func getter(d *ole.IDispatch) func(string) (any, error) {
	return func(name string) (any, error) {
		name, rest, deep := strings.Cut(name, ".")
		v, err := com.Get(d, name)
		if err != nil {
			return nil, err
		}
		defer v.Clear() //nolint:errcheck // releasing a reference
		if !deep {
			return v.Value(), nil
		}
		if of := v.ToIDispatch(); of != nil {
			return getter(of)(rest)
		}
		return nil, nil
	}
}

func (p *props) value(name string) any {
	if p.err != nil {
		return nil
	}
	v, err := p.get(name)
	if com.UnknownName(err) {
		return nil // the platform's version has no such property
	}
	p.err = err
	return v
}

func (p *props) str(name string) string {
	s, _ := p.value(name).(string)
	return s
}

func (p *props) bool(name string) bool {
	b, _ := p.value(name).(bool)
	return b
}

func (p *props) num(name string) float64 {
	switch x := p.value(name).(type) {
	case int32:
		return float64(x)
	case uint32:
		return float64(x)
	case int64:
		return float64(x)
	case uint64:
		return float64(int64(x)) //nolint:gosec // G115: 1C counts the freed memory below zero
	case float64:
		return x
	case string: // the PID
		n, _ := strconv.ParseFloat(x, 64)
		return n
	}
	return 0
}

// time is a date of 1C, which is a local one; the empty one is zero.
func (p *props) time(name string) time.Time {
	t, _ := p.value(name).(time.Time)
	if t.Year() < 2000 {
		return time.Time{}
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local)
}

func (p *props) int(name string) int { return int(p.num(name)) }

// read reads every object with f.
func read[T any](objects []*ole.IDispatch, f func(*props) T) ([]T, error) {
	out := make([]T, 0, len(objects))
	for _, d := range objects {
		p := &props{get: getter(d)}
		x := f(p)
		if p.err != nil {
			return nil, p.err
		}
		out = append(out, x)
	}
	return out, nil
}

func readSession(p *props) Session {
	s := Session{
		Number: p.int("SessionID"), Infobase: p.str("infoBase.Name"),
		User: p.str("userName"), App: p.str("AppID"), Host: p.str("Host"),
		Started: p.time("StartedAt"), LastActive: p.time("LastActiveAt"),
		Hibernate:     p.bool("Hibernate"),
		BlockedByDBMS: p.int("blockedByDBMS"), BlockedByLS: p.int("blockedByLS"),
		DurationCurrent: int64(p.num("durationCurrent")), MemoryCurrent: int64(p.num("MemoryCurrent")),
		DBProcInfo: p.str("dbProcInfo"),
		Process:    address(p, "process."),
	}
	s.ID = s.Infobase + ":" + strconv.Itoa(s.Number)
	if n := p.int("connection.ConnID"); n != 0 {
		s.Connection = strconv.Itoa(n)
	}
	return s
}

func readConnection(p *props) Connection {
	n := p.int("ConnID")
	return Connection{
		ID: strconv.Itoa(n), Number: n, Infobase: p.str("infoBase.Name"),
		Process: address(p, "process."), Host: p.str("Host"), App: p.str("Application"),
		Connected: p.time("ConnectedAt"), Session: p.int("SessionID"),
		BlockedByLS: p.int("blockedByLS"),
	}
}

// address is host:port of the working process whose properties begin with
// of: what the connector connects to it by, and its id.
func address(p *props, of string) string {
	host := p.str(of + "HostName")
	if host == "" {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(p.int(of+"MainPort")))
}

func readProcess(p *props) Process {
	uses := []string{"not-used", "used", "used-as-reserve"}
	use := ""
	if n := p.int("Use"); n >= 0 && n < len(uses) {
		use = uses[n]
	}
	return Process{
		ID: address(p, ""), Host: p.str("HostName"), Port: p.int("MainPort"), PID: p.int("PID"),
		Running: p.int("Running") != 0, Use: use, Started: p.time("StartedAt"),
		Memory: int64(p.num("MemorySize")) << 10, Connections: p.int("connections"),
		Performance: p.num("AvailablePerfomance"), AvgCallTime: p.num("AvgCallTime"),
		AvgDBCallTime: p.num("AvgDBCallTime"),
	}
}

func readInfobase(p *props) *Infobase {
	i := &Infobase{
		Name: p.str("Name"), SessionsDeny: p.bool("SessionsDenied"), JobsDeny: p.bool("ScheduledJobsDenied"),
		From: p.time("DeniedFrom"), To: p.time("DeniedTo"),
		Message: p.str("DeniedMessage"), Code: p.str("PermissionCode"),
	}
	i.ID, i.CodeSet = i.Name, i.Code != ""
	return i
}
