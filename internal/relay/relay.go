package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	ErrNoKeyLogin = errors.New("Сервер не разрешает вход по SSH-ключу. Включите PubkeyAuthentication в настройках SSH")
	errBusy       = errors.New("Операция уже выполняется")
	errNotFound   = errors.New("Посредник не найден")
)

// Relay is one saved server.
type Relay struct {
	ID string `json:"id"`
	Endpoint
	HostKey []byte  `json:"hostKey"` // the only key this server may present
	Key     []byte  `json:"key"`     // our private key (PEM) after protect
	Domain  string  `json:"domain,omitempty"`
	Forward Forward `json:"forward"` // last seen; the server is the source of truth
}

// AddRequest is what the administrator enters. Password is used once.
type AddRequest struct {
	Host        string `json:"host"`
	SSHPort     int    `json:"sshPort"`
	User        string `json:"user"`
	Password    string `json:"password"`
	Fingerprint string `json:"fingerprint"` // as confirmed by the administrator
	Domain      string `json:"domain"`
	ListenPort  int    `json:"listenPort"`
	TargetIP    string `json:"targetIp"`
	TargetPort  int    `json:"targetPort"`
}

// View is a Relay without its keys.
type View struct {
	ID         string `json:"id"`
	Host       string `json:"host"`
	Domain     string `json:"domain"`
	ListenPort int    `json:"listenPort"`
	Target     string `json:"target"`
	Extra      []int  `json:"extra"`
}

type CheckResult struct {
	SSH       bool        `json:"ssh"`
	Installed bool        `json:"installed"`
	Active    bool        `json:"active"`
	PortOpen  bool        `json:"portOpen"` // from this computer
	TargetOK  bool        `json:"targetOk"` // from the relay
	DomainOK  bool        `json:"domainOk"`
	Extra     []PortCheck `json:"extra"`
	DomainIPs []string    `json:"domainIps"`
	Error     string      `json:"error"`
}

// PortCheck is one extra port.
type PortCheck struct {
	Port     int  `json:"port"`
	Open     bool `json:"open"`     // from this computer
	TargetOK bool `json:"targetOk"` // from the relay
}

// Manager owns relays.json. mu guards the file and busy, never a network call.
type Manager struct {
	path string
	mu   sync.Mutex
	busy map[string]bool
}

func NewManager(path string) *Manager { return &Manager{path: path, busy: map[string]bool{}} }

func (m *Manager) load() ([]Relay, error) {
	data, err := os.ReadFile(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []Relay
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("Файл %s повреждён: %w", m.path, err)
	}
	return l, nil
}

// update rewrites the file atomically with what change returns.
func (m *Manager) update(change func([]Relay) ([]Relay, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.load()
	if err != nil {
		return err
	}
	if l, err = change(l); err != nil {
		return err
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(m.path), ".relays-*.tmp") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), m.path)
}

func (m *Manager) get(id string) (Relay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.load()
	if err != nil {
		return Relay{}, err
	}
	if i := slices.IndexFunc(l, func(r Relay) bool { return r.ID == id }); i >= 0 {
		return l[i], nil
	}
	return Relay{}, errNotFound
}

func (m *Manager) setForward(id string, f Forward) error {
	return m.update(func(l []Relay) ([]Relay, error) {
		for i := range l {
			if l[i].ID == id {
				l[i].Forward = f
			}
		}
		return l, nil
	})
}

// syncForward saves what a check read unless the record changed since the check
// began (seen): a concurrent Retarget is newer.
func (m *Manager) syncForward(id string, seen, f Forward) error {
	return m.update(func(l []Relay) ([]Relay, error) {
		for i := range l {
			if l[i].ID == id && l[i].Forward.equal(seen) {
				l[i].Forward = f
			}
		}
		return l, nil
	})
}

// begin marks key as in use; the second operation on one server is refused.
func (m *Manager) begin(key string) (end func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy[key] {
		return nil, errBusy
	}
	m.busy[key] = true
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.busy, key)
	}, nil
}

func (m *Manager) List() ([]View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.load()
	out := make([]View, 0, len(l))
	for _, r := range l {
		out = append(out, View{r.ID, r.Host, r.Domain, r.Forward.ListenPort, r.Forward.Target.String(), r.Forward.Extra})
	}
	return out, err
}

func (m *Manager) Fingerprint(ctx context.Context, host string, port int) (string, error) {
	if err := errors.Join(checkHost(host), checkPort(port)); err != nil {
		return "", err
	}
	k, err := FetchHostKey(ctx, Endpoint{Host: host, Port: port})
	if err != nil {
		return "", err
	}
	return ssh.FingerprintSHA256(k), nil
}

func checkHost(h string) error {
	if h == "" || strings.ContainsAny(h, " \t\r\n/@") {
		return errors.New("Укажите IP или домен посредника")
	}
	return nil
}

func checkPort(p int) error {
	if p < 1 || p > 65535 {
		return errors.New("Порт должен быть от 1 до 65535")
	}
	return nil
}

// parseTarget accepts only a routable IP that is not the relay: a domain may
// point at the relay itself, which would loop.
func parseTarget(ctx context.Context, relayHost, ip string, port int) (netip.AddrPort, error) {
	if err := checkPort(port); err != nil {
		return netip.AddrPort{}, err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return netip.AddrPort{}, errors.New("Зарубежный адрес должен быть IP, а не доменом")
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.Zone() != "" {
		return netip.AddrPort{}, errors.New("Этот IP нельзя использовать как зарубежный адрес")
	}
	if slices.Contains(resolve(ctx, relayHost), a) {
		return netip.AddrPort{}, errors.New("Зарубежный адрес совпадает с адресом посредника")
	}
	return netip.AddrPortFrom(a, uint16(port)), nil
}

func resolve(ctx context.Context, host string) []netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	for i := range ips {
		ips[i] = ips[i].Unmap()
	}
	return ips
}

// newKey returns a private key in PEM and its authorized_keys line.
func newKey() (private []byte, line string, err error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, "", err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, "", err
	}
	return pem.EncodeToMemory(block), keyLine(signer), nil
}

func keyLine(s ssh.Signer) string {
	return "restrict " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))) + " kub-connect-relay"
}

func (r Relay) login(ctx context.Context) (*client, ssh.Signer, error) {
	hostKey, err := ssh.ParsePublicKey(r.HostKey)
	if err != nil {
		return nil, nil, err
	}
	private, err := unprotect(r.Key)
	if err != nil {
		return nil, nil, errors.New("Не удалось расшифровать ключ. Откройте приложение под той же учётной записью Windows, под которой добавляли посредника")
	}
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		return nil, nil, err
	}
	c, err := dial(ctx, r.Endpoint, hostKey, ssh.PublicKeys(signer))
	if errors.Is(err, ErrAuth) {
		err = ErrNoKeyLogin
	}
	return c, signer, err
}

// Add installs a key and the relay. On failure the server and the file are left
// as they were, except after ErrInterrupted.
func (m *Manager) Add(ctx context.Context, q AddRequest) error {
	q.Host, q.User, q.Domain = strings.TrimSpace(q.Host), strings.TrimSpace(q.User), strings.TrimSpace(q.Domain)
	if err := checkHost(q.Host); err != nil {
		return err
	}
	if q.User == "" {
		return errors.New("Укажите логин")
	}
	for _, p := range []int{q.SSHPort, q.ListenPort} {
		if err := checkPort(p); err != nil {
			return err
		}
	}
	if q.ListenPort == q.SSHPort {
		return errors.New("Порт посредника совпадает с портом SSH")
	}
	target, err := parseTarget(ctx, q.Host, q.TargetIP, q.TargetPort)
	if err != nil {
		return err
	}
	e := Endpoint{Host: q.Host, Port: q.SSHPort, User: q.User}
	end, err := m.begin(net.JoinHostPort(e.Host, strconv.Itoa(e.Port)))
	if err != nil {
		return err
	}
	defer end()
	m.mu.Lock()
	l, err := m.load()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(l, func(r Relay) bool { return r.Host == e.Host && r.Port == e.Port }) {
		return errors.New("Этот посредник уже добавлен")
	}

	hostKey, err := FetchHostKey(ctx, e)
	if err != nil {
		return err
	}
	if ssh.FingerprintSHA256(hostKey) != q.Fingerprint {
		return ErrHostKeyChanged
	}
	// The same machine under another name: removing one record would break the other.
	if i := slices.IndexFunc(l, func(r Relay) bool { return bytes.Equal(r.HostKey, hostKey.Marshal()) }); i >= 0 {
		return fmt.Errorf("Сервер с таким же отпечатком уже добавлен: %s", l[i].Host)
	}
	private, line, err := newKey()
	if err != nil {
		return err
	}
	r := Relay{ID: newID(), Endpoint: e, HostKey: hostKey.Marshal(), Domain: q.Domain, Forward: Forward{ListenPort: q.ListenPort, Target: target}}
	if r.Key, err = protect(private); err != nil {
		return err
	}

	byPassword, err := dial(ctx, e, hostKey, passwordAuth(q.Password)...)
	if err != nil {
		return err
	}
	defer byPassword.Close()
	if err := byPassword.checkRoot(ctx); err != nil {
		return err
	}
	if err = byPassword.addKey(ctx, line); err == nil {
		err = m.install(ctx, r)
	}
	// Interrupted by a lost link, the relay may be up: keep the key and the record
	// so the administrator can check or remove it.
	if err == nil || errors.Is(err, ErrInterrupted) {
		return err
	}
	// Undo even if the caller gave up. If the key cannot be taken back, keep the
	// record: with it the administrator can still check and remove the relay.
	undo := context.WithoutCancel(ctx)
	if byPassword.removeKey(undo, line) == nil {
		return errors.Join(err, m.Forget(r.ID))
	}
	return err
}

// install proves that r's key works, saves r and sets up the relay.
func (m *Manager) install(ctx context.Context, r Relay) error {
	c, _, err := r.login(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// Set up earlier, perhaps from another computer: keep its extra ports.
	st, err := c.status(ctx)
	if errors.Is(err, ErrInterrupted) {
		return ErrUnreachable // nothing has been changed yet: Add must clean up
	}
	if err != nil {
		return err
	}
	r.Forward.Extra = slices.DeleteFunc(st.Forward.Extra, func(p int) bool { return p == r.Forward.ListenPort })
	if err := m.update(func(l []Relay) ([]Relay, error) { return append(l, r), nil }); err != nil {
		return err
	}
	return c.apply(ctx, r.Forward)
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Check looks at every link of the chain separately.
func (m *Manager) Check(ctx context.Context, id string) CheckResult {
	r, err := m.get(id)
	if err != nil {
		return CheckResult{Error: err.Error()}
	}
	var res CheckResult
	var wg sync.WaitGroup
	if r.Domain != "" {
		wg.Go(func() {
			relayIPs := resolve(ctx, r.Host)
			ips := resolve(ctx, r.Domain)
			for _, ip := range ips {
				res.DomainIPs = append(res.DomainIPs, ip.String())
			}
			// Every address must be the relay's, or some clients go elsewhere.
			res.DomainOK = len(ips) > 0 && !slices.ContainsFunc(ips, func(ip netip.Addr) bool { return !slices.Contains(relayIPs, ip) })
		})
	}
	st, err := m.remoteStatus(ctx, r, &res)
	if err != nil {
		res.Error = err.Error()
	}
	port := r.Forward.ListenPort
	if st.Installed {
		res.Installed, res.Active, res.TargetOK = true, st.Active, st.TargetOK
		port = st.Forward.ListenPort
		if !st.Forward.equal(r.Forward) {
			if err := m.syncForward(id, r.Forward, st.Forward); err != nil {
				res.Error = err.Error()
			}
		}
	}
	res.Extra = make([]PortCheck, len(st.Forward.Extra))
	for i, p := range st.Forward.Extra {
		wg.Go(func() { res.Extra[i] = PortCheck{p, portOpen(ctx, r.Host, p), st.ExtraOK[p]} })
	}
	res.PortOpen = portOpen(ctx, r.Host, port)
	wg.Wait()
	return res
}

func portOpen(ctx context.Context, host string, port int) bool {
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err == nil {
		conn.Close()
	}
	return err == nil
}

func (m *Manager) remoteStatus(ctx context.Context, r Relay, res *CheckResult) (RemoteStatus, error) {
	c, _, err := r.login(ctx)
	if err != nil {
		return RemoteStatus{}, err
	}
	defer c.Close()
	res.SSH = true
	return c.status(ctx)
}

// open logs in to a saved relay for a changing operation.
func (m *Manager) open(ctx context.Context, id string) (r Relay, c *client, key ssh.Signer, end func(), err error) {
	if r, err = m.get(id); err != nil {
		return
	}
	release, err := m.begin(id)
	if err != nil {
		return
	}
	if c, key, err = r.login(ctx); err != nil {
		release()
		return
	}
	return r, c, key, func() { c.Close(); release() }, nil
}

func (m *Manager) Retarget(ctx context.Context, id, ip string, port int) error {
	r, c, _, end, err := m.open(ctx, id)
	if err != nil {
		return err
	}
	defer end()
	target, err := parseTarget(ctx, r.Host, ip, port)
	if err != nil {
		return err
	}
	st, err := c.status(ctx)
	if err != nil {
		return err
	}
	f := r.Forward
	if st.Installed {
		f = st.Forward
	}
	f.Target = target
	if err := c.apply(ctx, f); err != nil {
		return err
	}
	return m.setForward(id, f)
}

const maxExtra = 10

// SetExtra replaces the list of extra ports.
func (m *Manager) SetExtra(ctx context.Context, id string, ports []int) error {
	ports = slices.Sorted(slices.Values(ports))
	if len(ports) > maxExtra {
		return fmt.Errorf("Можно добавить не больше %d портов", maxExtra)
	}
	for i, p := range ports {
		if err := checkPort(p); err != nil {
			return err
		}
		if i > 0 && ports[i-1] == p {
			return fmt.Errorf("Порт %d указан дважды", p)
		}
	}
	r, c, _, end, err := m.open(ctx, id)
	if err != nil {
		return err
	}
	defer end()
	st, err := c.status(ctx)
	if err != nil {
		return err
	}
	if !st.Installed {
		return errors.New("Пересылка на сервере не установлена. Укажите зарубежный адрес заново.")
	}
	f := st.Forward
	if slices.Contains(ports, r.Port) {
		return fmt.Errorf("Порт %d занят SSH", r.Port)
	}
	if slices.Contains(ports, f.ListenPort) {
		return fmt.Errorf("Порт %d уже пересылается как основной", f.ListenPort)
	}
	f.Extra = ports
	if err := c.apply(ctx, f); err != nil {
		return err
	}
	return m.setForward(id, f)
}

// Remove deletes what the app created on the server, then the record.
func (m *Manager) Remove(ctx context.Context, id string) error {
	_, c, key, end, err := m.open(ctx, id)
	if err != nil {
		return err
	}
	defer end()
	if err := c.uninstall(ctx); err != nil {
		return err
	}
	if err := c.removeKey(ctx, keyLine(key)); err != nil {
		return err
	}
	return m.Forget(id)
}

// Forget deletes only the local record.
func (m *Manager) Forget(id string) error {
	return m.update(func(l []Relay) ([]Relay, error) {
		return slices.DeleteFunc(l, func(r Relay) bool { return r.ID == id }), nil
	})
}
