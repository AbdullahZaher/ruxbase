package main

import (
	"bytes"
	"crypto/ed25519"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

type sseRecoveryTrustFile struct {
	Version   int                               `json:"version"`
	Identity  state.SSERecoveryEvidenceIdentity `json:"identity"`
	PublicKey string                            `json:"publicKey"`
}

func readSSERecoveryPrivateKey(envName string) (ed25519.PrivateKey, error) {
	if envName == "" {
		return nil, errors.New("SSE recovery signing-key environment variable name is required")
	}
	value, ok := os.LookupEnv(envName)
	if !ok || value == "" {
		return nil, fmt.Errorf("SSE recovery signing key is missing from environment variable %s", envName)
	}
	return decodeSSERecoveryPrivateKey(value)
}

func readSSERecoveryPrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	const maxEncodedKey = 128
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect SSE recovery signing key file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > maxEncodedKey {
		return nil, errors.New("SSE recovery signing key file must be a small regular file accessible only to its owner")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open SSE recovery signing key file: %w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("SSE recovery signing key file changed while opening it")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEncodedKey+1))
	if err != nil || len(data) > maxEncodedKey {
		return nil, errors.New("could not read a bounded SSE recovery signing key file")
	}
	return decodeSSERecoveryPrivateKey(string(bytes.TrimSpace(data)))
}

func decodeSSERecoveryPrivateKey(value string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(value)
	}
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("SSE recovery signing key must be a base64-encoded 64-byte Ed25519 private key")
	}
	if !bytes.Equal(raw, ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])) {
		return nil, errors.New("SSE recovery signing key is not a valid Ed25519 private key")
	}
	return ed25519.PrivateKey(raw), nil
}

func consumeSSERecoveryPrivateKey(envName string) (ed25519.PrivateKey, error) {
	key, err := readSSERecoveryPrivateKey(envName)
	if err != nil {
		return nil, err
	}
	if err := os.Unsetenv(envName); err != nil {
		return nil, fmt.Errorf("remove SSE recovery signing key from child process environment: %w", err)
	}
	return key, nil
}

func buildSSERecoveryEvidenceIdentity(
	campaignID string,
	campaignDir string,
	toolRepoDir string,
	toolBinaryPath string,
	buildRevision string,
	buildModified string,
	privateKey ed25519.PrivateKey,
	formal bool,
	v2 bool,
) (state.SSERecoveryEvidenceIdentity, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return state.SSERecoveryEvidenceIdentity{}, errors.New("invalid SSE recovery signing key")
	}
	raw, err := os.ReadFile(filepath.Join(campaignDir, "candidate-manifest.json"))
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, fmt.Errorf("read frozen candidate manifest: %w", err)
	}
	var candidate state.CandidateManifest
	if err := json.Unmarshal(raw, &candidate); err != nil {
		return state.SSERecoveryEvidenceIdentity{}, fmt.Errorf("parse frozen candidate manifest: %w", err)
	}
	if candidate.CampaignID != campaignID {
		return state.SSERecoveryEvidenceIdentity{}, errors.New("frozen candidate campaign does not match requested campaign")
	}
	schema := 0
	if formal {
		// The frozen candidate must carry the profile compiled into THIS tool; otherwise the campaign
		// was frozen under a different or absent profile and must not run as a qualifying campaign.
		want := state.CurrentProfileBinding()
		if candidate.QualificationProfileID != want.ID || candidate.QualificationProfileSHA256 != want.SHA256 {
			return state.SSERecoveryEvidenceIdentity{}, fmt.Errorf("frozen candidate is not bound to qualification profile %s (%s)", want.ID, want.SHA256)
		}
	}
	if formal || v2 {
		// V2 positive outcomes come only from the pool's independent evidence producer.
		schema = state.SSERecoveryEvidenceSchemaV2
	}
	if !validSSEGitRevision(candidate.GitCommitSHA) || !validSSESHA256(candidate.LinuxBinarySHA256) {
		return state.SSERecoveryEvidenceIdentity{}, errors.New("frozen candidate lacks a valid revision or binary SHA-256")
	}

	cmd := exec.Command("git", "-C", toolRepoDir, "rev-parse", "HEAD")
	output, err := cmd.Output()
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, fmt.Errorf("read tooling checkout revision: %w", err)
	}
	revision := strings.TrimSpace(string(output))
	if !validSSEGitRevision(revision) || revision != buildRevision || buildModified != "false" {
		return state.SSERecoveryEvidenceIdentity{}, errors.New("running soak binary is not identified as an unmodified build of the tooling checkout")
	}
	cmd = exec.Command("git", "-C", toolRepoDir, "status", "--porcelain", "--untracked-files=all")
	output, err = cmd.Output()
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, fmt.Errorf("inspect tooling checkout cleanliness: %w", err)
	}
	if len(strings.TrimSpace(string(output))) != 0 {
		return state.SSERecoveryEvidenceIdentity{}, errors.New("tooling checkout is dirty")
	}
	toolBinarySHA256, err := state.FileSHA256(toolBinaryPath)
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, fmt.Errorf("hash running soak binary: %w", err)
	}
	return state.SSERecoveryEvidenceIdentity{
		CampaignID:       campaignID,
		AppRevision:      candidate.GitCommitSHA,
		AppBinarySHA256:  strings.ToLower(candidate.LinuxBinarySHA256),
		ToolRevision:     revision,
		ToolBinarySHA256: toolBinarySHA256,
		SignerKeySHA256:  state.SSERecoveryEvidencePublicKeyHash(privateKey.Public().(ed25519.PublicKey)),
		SchemaVersion:    schema,
	}, nil
}

func currentSSERecoveryBuildVCS() (revision, modified string, err error) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", "", errors.New("running soak binary has no Go build information")
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	if revision == "" || modified == "" {
		return "", "", errors.New("running soak binary is missing VCS build metadata")
	}
	return revision, modified, nil
}

func newSSERecoveryProcessInstance() (string, error) {
	var raw [16]byte
	if _, err := cryptorand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("create SSE recovery process identity: %w", err)
	}
	return "process-" + hex.EncodeToString(raw[:]), nil
}

func validSSEGitRevision(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validSSESHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func writeSSERecoveryTrustFile(
	path string,
	evidenceDir string,
	identity state.SSERecoveryEvidenceIdentity,
	publicKey ed25519.PublicKey,
) error {
	if len(publicKey) != ed25519.PublicKeySize ||
		identity.SignerKeySHA256 != state.SSERecoveryEvidencePublicKeyHash(publicKey) {
		return errors.New("SSE recovery trust identity does not match public key")
	}
	if path == "" {
		return errors.New("SSE recovery trust-file path is required")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	absEvidence, err := filepath.Abs(evidenceDir)
	if err != nil {
		return err
	}
	if isPathWithin(absPath, absEvidence) {
		return errors.New("SSE recovery trust file must be outside campaign evidence")
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return fmt.Errorf("create SSE recovery trust-file directory: %w", err)
	}
	if err := ensureExternalSSETrustPath(absPath, absEvidence); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(sseRecoveryTrustFile{
		Version:   1,
		Identity:  identity,
		PublicKey: hex.EncodeToString(publicKey),
	}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(absPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			existingIdentity, existingPublicKey, readErr := readSSERecoveryTrustFile(absPath, absEvidence)
			if readErr != nil {
				return fmt.Errorf("existing external SSE recovery trust file is not reusable: %w", readErr)
			}
			if existingIdentity != identity || !bytes.Equal(existingPublicKey, publicKey) {
				return errors.New("existing external SSE recovery trust file does not match the pinned identity and key")
			}
			return nil
		}
		return fmt.Errorf("create external SSE recovery trust file: %w", err)
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(absPath)
		return fmt.Errorf("write external SSE recovery trust file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(absPath)
		return fmt.Errorf("sync external SSE recovery trust file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(absPath)
		return fmt.Errorf("close external SSE recovery trust file: %w", err)
	}
	return nil
}

func readSSERecoveryTrustFile(path string, evidenceDir string) (state.SSERecoveryEvidenceIdentity, ed25519.PublicKey, error) {
	if path == "" {
		return state.SSERecoveryEvidenceIdentity{}, nil, errors.New("SSE recovery trust-file path is required")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, nil, err
	}
	absEvidence, err := filepath.Abs(evidenceDir)
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, nil, err
	}
	if err := ensureExternalSSETrustPath(absPath, absEvidence); err != nil {
		return state.SSERecoveryEvidenceIdentity{}, nil, err
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return state.SSERecoveryEvidenceIdentity{}, nil, fmt.Errorf("read external SSE recovery trust file: %w", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var trust sseRecoveryTrustFile
	if err := decoder.Decode(&trust); err != nil {
		return state.SSERecoveryEvidenceIdentity{}, nil, fmt.Errorf("parse external SSE recovery trust file: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return state.SSERecoveryEvidenceIdentity{}, nil, errors.New("external SSE recovery trust file contains trailing data")
	}
	publicKeyRaw, err := hex.DecodeString(trust.PublicKey)
	if err != nil || len(publicKeyRaw) != ed25519.PublicKeySize {
		return state.SSERecoveryEvidenceIdentity{}, nil, errors.New("external SSE recovery trust file has an invalid public key")
	}
	publicKey := ed25519.PublicKey(publicKeyRaw)
	if trust.Version != 1 || trust.Identity.SignerKeySHA256 != state.SSERecoveryEvidencePublicKeyHash(publicKey) {
		return state.SSERecoveryEvidenceIdentity{}, nil, errors.New("external SSE recovery trust identity is invalid")
	}
	return trust.Identity, publicKey, nil
}

func ensureExternalSSETrustPath(path, evidenceDir string) error {
	realEvidence, err := resolveSSEPath(evidenceDir)
	if err != nil {
		return fmt.Errorf("resolve campaign evidence directory: %w", err)
	}
	realPath, err := resolveSSEPath(path)
	if err != nil {
		return fmt.Errorf("resolve SSE recovery trust path: %w", err)
	}
	if isPathWithin(realPath, realEvidence) {
		return errors.New("SSE recovery trust file must be outside campaign evidence")
	}
	return nil
}

func resolveSSEPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	current := absolute
	var suffix []string
	for {
		resolved, resolveErr := filepath.EvalSymlinks(current)
		if resolveErr == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(resolveErr) {
			return "", resolveErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", resolveErr
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

func isPathWithin(path, dir string) bool {
	relative, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
}

// loadSSERecoveryVerificationInputs reads the external trust inputs for evidence
// reconciliation. A mandatory request without them fails before any verdict is formed.
func loadSSERecoveryVerificationInputs(trustFile string, require bool, evidenceDir string) (*state.SSERecoveryEvidenceIdentity, ed25519.PublicKey, error) {
	if trustFile == "" {
		if require {
			return nil, nil, errors.New("--require-sse-recovery-evidence requires --sse-recovery-trust-file")
		}
		return nil, nil, nil
	}
	identity, publicKey, err := readSSERecoveryTrustFile(trustFile, evidenceDir)
	if err != nil {
		return nil, nil, err
	}
	return &identity, publicKey, nil
}

// startSSERecoveryContinuity records this process's continuity with the existing signed ledger and
// restores verified replay cursors. An unverifiable restart is never repaired: the evidence fails
// closed at reconciliation. It then keeps the durable state current.
func startSSERecoveryContinuity(store *state.Store, campDir string, identity state.SSERecoveryEvidenceIdentity, process string, key ed25519.PrivateKey, pool *journeys.SSEPool) error {
	restored, outcome, err := store.StartSSERecoveryProcess(identity, process, key)
	if err != nil {
		return fmt.Errorf("record SSE recovery process continuity: %w", err)
	}
	switch outcome {
	case "first_process":
	case "continuity_verified":
		cursors := make(map[int]journeys.RestoredCursor, len(restored.Subscribers))
		for _, sub := range restored.Subscribers {
			var idx int
			if _, err := fmt.Sscanf(sub.SubscriberID, "subscriber-%d", &idx); err == nil && sub.LastEventID != "" {
				cursors[idx] = journeys.RestoredCursor{PrincipalID: sub.PrincipalID, TenantID: sub.TenantID, LastEventID: sub.LastEventID}
			}
		}
		pool.RestoreCursors(cursors)
		log.Printf("[soak] SSE recovery continuity verified; restored %d replay cursor(s)", len(cursors))
	default:
		log.Printf("[soak] ERROR: SSE recovery continuity could not be verified (%s); this campaign's recovery evidence will not qualify", outcome)
	}
	go func() {
		for range time.Tick(10 * time.Second) {
			persistSSERecoveryState(store, campDir, identity.CampaignID, process, pool)
		}
	}()
	return nil
}

// persistSSERecoveryState writes the durable recovery state anchored to the current ledger tail.
func persistSSERecoveryState(store *state.Store, campDir, campaignID, process string, pool *journeys.SSEPool) {
	cp := store.Snapshot()
	if cp.SSERecoveryEvidenceSeq == 0 {
		return
	}
	st := state.SSERecoveryState{CampaignID: campaignID, ProcessInstance: process, LedgerSeq: cp.SSERecoveryEvidenceSeq, LedgerHash: cp.SSERecoveryEvidenceHash}
	for idx, c := range pool.CursorSnapshot() {
		st.Subscribers = append(st.Subscribers, state.SSERecoverySubscriberState{
			SubscriberID: fmt.Sprintf("subscriber-%d", idx), PrincipalID: c.PrincipalID, TenantID: c.TenantID, LastEventID: c.LastEventID,
		})
	}
	if err := state.WriteSSERecoveryState(campDir, st); err != nil {
		log.Printf("[soak] could not persist SSE recovery state: %v", err)
	}
}
