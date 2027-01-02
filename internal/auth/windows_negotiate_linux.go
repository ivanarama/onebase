package auth

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

//go:embed kerberos_accept.py
var kerberosAcceptor string

// Each pre-authentication exchange starts a process with native libraries.
// Bound both simultaneous processes and their lifetime, including on disconnect.
// A login that finds every slot busy waits up to kerberosAcceptWait in a queue
// of kerberosAcceptQueue logins instead of failing at once.
const (
	kerberosAcceptWorkers = 4
	kerberosAcceptQueue   = 32
	kerberosAcceptWait    = 3 * time.Second
)

var kerberosAcceptSlots = newAcceptSlots(kerberosAcceptWorkers, kerberosAcceptQueue, kerberosAcceptWait)

func acceptWindowsTicket(ctx context.Context, settings DomainSettings, ticket []byte) (string, []byte, error) {
	realm, keytab := settings.Realm, settings.Keytab
	if realm == "" || !filepath.IsAbs(keytab) || len(ticket) == 0 || len(ticket) > maxWindowsTicket {
		return "", nil, errors.New("вход через Kerberos: отсутствует конфигурация или неверный размер билета")
	}
	release, err := kerberosAcceptSlots.acquire(ctx)
	if err != nil {
		return "", nil, err
	}
	defer release()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// The system interpreter runs only embedded code in isolated mode. The
	// binary ticket is passed on stdin, never in a command line or a log.
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-I", "-c", kerberosAcceptor, settings.SPN, realm, keytab) //nolint:gosec // G204: fixed executable and script; operator settings are separate arguments.
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(ticket)
	cmd.Stderr = io.Discard
	cmd.Env = []string{"LANG=C.UTF-8", "KRB5RCACHENAME=dfl:"}
	for _, key := range []string{"KRB5_CONFIG", "KRB5RCACHEDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	output, err := cmd.Output()
	if err != nil {
		// Поломку помощника видно в обычном журнале, отклонённый билет — в Debug.
		return "", nil, kerberosHelperFailure(ctx, err)
	}
	sid, reply, ok := bytes.Cut(output, []byte{'\n'})
	if !ok || !validDomainUserSID(string(sid)) || len(reply) > maxWindowsTicket {
		return "", nil, errors.New("вход через Kerberos: неверный ответ службы проверки билетов")
	}
	return string(sid), reply, nil
}
