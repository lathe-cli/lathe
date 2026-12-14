package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
	"gopkg.in/yaml.v3"
)

type credentialWrite struct {
	service  string
	account  string
	hostname string
	slot     string
}

func (h *Hosts) saveCredentials() (result error) {
	_, current, err := readSnapshot(h.path)
	if err != nil {
		return err
	}
	if current != h.snapshot {
		return errors.New("configuration changed since it was loaded. Load it again before saving")
	}
	mode, err := credentialMode(h.path)
	if err != nil {
		return err
	}
	var writes []credentialWrite
	var replaced []string
	committed := false
	defer func() {
		if committed {
			return
		}
		latest, err := loadHostsPath(h.path)
		if err != nil && len(writes) != 0 {
			result = errors.Join(result, errors.New("credential save state is uncertain; restore hosts.yml access and retry auth login or auth logout"))
			return
		}
		for _, write := range writes {
			if current := latest.stored[write.hostname]; current.CredentialStorage == "keyring" && current.CredentialSlot == write.slot {
				continue
			}
			if err := credentialKeyring.Delete(write.service, write.account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				result = errors.Join(result, errors.New("OS keyring cleanup failed; run auth logout for the affected host after unlocking the keyring"))
			}
		}
	}()
	desired := make(map[string]storedHost, len(h.entries))
	for _, name := range h.Names() {
		entry := h.entries[name]
		old := h.stored[name]
		if !h.changed[name] {
			if old.CredentialStorage == "keyring" {
				entry = (hostSecrets{}).apply(entry)
			}
			desired[name] = storedHost{HostEntry: entry, CredentialStorage: old.CredentialStorage, CredentialSlot: old.CredentialSlot}
			continue
		}
		next, write, err := h.prepareCredential(name, entry, old, mode)
		if err != nil {
			return err
		}
		if write != nil {
			writes = append(writes, *write)
			replaced = append(replaced, name)
		}
		desired[name] = next
	}
	data, err := yaml.Marshal(desired)
	if err != nil {
		return err
	}
	deleted := false
	for name, old := range h.stored {
		if old.CredentialStorage != "keyring" || desired[name].CredentialStorage == "keyring" {
			continue
		}
		deleted = true
		if err := h.deleteCredentials(name); err != nil {
			return err
		}
	}
	if err := saveSnapshot(h.path, data, &h.snapshot); err != nil {
		if deleted {
			return fmt.Errorf("OS keyring credentials were removed but hosts.yml was not updated; run auth logout again: %w", err)
		}
		return err
	}
	committed = true
	h.stored = desired
	h.changed, h.logins = nil, nil
	for _, name := range replaced {
		entry := desired[name]
		if entry.CredentialStorage == "keyring" {
			other := "a"
			if entry.CredentialSlot == "a" {
				other = "b"
			}
			service, account, err := h.credentialAddress(name, other)
			if err == nil {
				_ = credentialKeyring.Delete(service, account)
			}
		}
	}
	return nil
}

func (h *Hosts) prepareCredential(name string, entry HostEntry, old storedHost, mode string) (storedHost, *credentialWrite, error) {
	next := storedHost{HostEntry: entry}
	secret := secretsOf(entry)
	if old.CredentialStorage == "keyring" && !h.logins[name] {
		previous, err := h.readCredential(name, old.HostEntry)
		if err != nil {
			return storedHost{}, nil, err
		}
		if secret == secretsOf(previous) {
			next.HostEntry = (hostSecrets{}).apply(entry)
			next.CredentialStorage, next.CredentialSlot = "keyring", old.CredentialSlot
			return next, nil, nil
		}
	}
	_, existing := h.stored[name]
	if secret.empty() || mode == "file" && (old.CredentialStorage != "keyring" || h.logins[name]) || existing && old.CredentialStorage != "keyring" && !h.logins[name] {
		return next, nil, nil
	}
	payload, err := json.Marshal(secret)
	if err != nil {
		return storedHost{}, nil, errors.New("cannot encode OS keyring credential")
	}
	if len(payload) > 2560 {
		if old.CredentialStorage == "keyring" || mode == "keyring" {
			return storedHost{}, nil, errors.New("credential exceeds the OS keyring size limit; run auth login with LATHE_CREDENTIAL_STORAGE=file")
		}
		return next, nil, nil
	}
	slot := "a"
	if old.CredentialSlot == "a" {
		slot = "b"
	}
	service, account, err := h.credentialAddress(name, slot)
	if err != nil {
		return storedHost{}, nil, err
	}
	if err := credentialKeyring.Set(service, account, string(payload)); err != nil {
		if old.CredentialStorage == "keyring" || mode == "keyring" {
			return storedHost{}, nil, errors.New("cannot save OS keyring credential; unlock the keyring or run auth login with LATHE_CREDENTIAL_STORAGE=file")
		}
		return next, nil, nil
	}
	next.HostEntry = (hostSecrets{}).apply(entry)
	next.CredentialStorage, next.CredentialSlot = "keyring", slot
	return next, &credentialWrite{service: service, account: account, hostname: name, slot: slot}, nil
}

func (h *Hosts) deleteCredentials(name string) error {
	if strings.TrimSpace(os.Getenv("LATHE_CREDENTIAL_STORAGE")) != "keyring" && keyringSessionUnavailable() {
		return errors.New("OS keyring is disabled in this session; use LATHE_CREDENTIAL_STORAGE=keyring to remove its credentials")
	}
	for _, slot := range []string{"a", "b"} {
		service, account, err := h.credentialAddress(name, slot)
		if err != nil {
			return err
		}
		if err := credentialKeyring.Delete(service, account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return errors.New("cannot remove OS keyring credentials; unlock the keyring and run auth logout again")
		}
	}
	return nil
}
