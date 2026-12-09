package store

import (
	"encoding/json"
	"errors"
	"fmt"
)

const pluginOwnersKey = "plugin_owners"

type PluginOwnersBook struct {
	Initialized bool `json:"initialized,omitempty"`

	UpgradeSlots map[string]string `json:"upgrade_slots,omitempty"`

	UpgradePlatform map[string]bool `json:"upgrade_platform,omitempty"`

	UpgradeT0Hashes map[string]string             `json:"upgrade_t0_hashes,omitempty"`
	Plugins         map[string]*PluginOwnerRecord `json:"plugins,omitempty"`
}

type PluginOwnerRecord struct {
	DataPublisher     string                   `json:"data_publisher,omitempty"`
	DataPlatform      bool                     `json:"data_platform,omitempty"`
	DataPackageHash   string                   `json:"data_package_hash,omitempty"`
	Unowned           bool                     `json:"unowned,omitempty"`
	GrantOwner        *GrantOwner              `json:"grant_owner,omitempty"`
	GrantsWithheld    *PluginGrantsWithheld    `json:"grants_withheld,omitempty"`
	Standing          map[string]StandingOwner `json:"standing,omitempty"`
	SetAside          []PluginSetAside         `json:"set_aside,omitempty"`
	PendingSetAside   *PluginSetAside          `json:"pending_set_aside,omitempty"`
	PendingKeyMarkers []string                 `json:"pending_key_markers,omitempty"`
}

type GrantOwner struct {
	Tier            string `json:"tier"`
	PublisherID     string `json:"publisher_id,omitempty"`
	PlatformRelease bool   `json:"platform_release,omitempty"`
	PackageHash     string `json:"package_hash,omitempty"`
	GrantDigest     string `json:"grant_digest"`
}

type PluginGrantsWithheld struct {
	PriorPublisher string `json:"prior_publisher,omitempty"`
	Reason         string `json:"reason"`
}

type StandingOwner struct {
	Tier            string `json:"tier"`
	PublisherID     string `json:"publisher_id,omitempty"`
	PlatformRelease bool   `json:"platform_release,omitempty"`
	PackageHash     string `json:"package_hash,omitempty"`
}

type PluginSetAside struct {
	BucketID        string         `json:"bucket_id"`
	PublisherID     string         `json:"publisher_id,omitempty"`
	PlatformRelease bool           `json:"platform_release,omitempty"`
	Reason          string         `json:"reason,omitempty"`
	SetAsideAt      string         `json:"set_aside_at"`
	Settings        map[string]any `json:"settings,omitempty"`
}

func validatePluginOwnersBook(book *PluginOwnersBook) error {
	if book == nil {
		return nil
	}
	for id, rec := range book.Plugins {
		if rec == nil {
			continue
		}
		dataOwners := 0
		if rec.DataPlatform {
			dataOwners++
		}
		if rec.DataPublisher != "" {
			dataOwners++
		}
		if rec.DataPackageHash != "" {
			dataOwners++
		}
		if rec.Unowned {
			dataOwners++
		}
		if dataOwners > 1 {
			return fmt.Errorf("plugin owners metadata: contradictory data owner for %s", id)
		}
		if rec.GrantOwner != nil {
			grantOwners := 0
			if rec.GrantOwner.PlatformRelease {
				grantOwners++
			}
			if rec.GrantOwner.PublisherID != "" {
				grantOwners++
			}
			if rec.GrantOwner.PackageHash != "" {
				grantOwners++
			}
			if grantOwners > 1 {
				return fmt.Errorf("plugin owners metadata: contradictory grant owner for %s", id)
			}
		}
		for op, so := range rec.Standing {
			standingOwners := 0
			if so.PlatformRelease {
				standingOwners++
			}
			if so.PublisherID != "" {
				standingOwners++
			}
			if so.PackageHash != "" {
				standingOwners++
			}
			if standingOwners > 1 {
				return fmt.Errorf("plugin owners metadata: contradictory standing owner %s for %s", op, id)
			}
		}
	}
	return nil
}

func (s *Store) PluginOwners() (*PluginOwnersBook, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := s.getRuntimeMeta(pluginOwnersKey)
	if err != nil {
		return nil, err
	}
	book := &PluginOwnersBook{}
	if v == "" {
		return book, nil
	}
	if err := json.Unmarshal([]byte(v), book); err != nil {
		return nil, fmt.Errorf("plugin owners metadata: %w", err)
	}
	if err := validatePluginOwnersBook(book); err != nil {
		return nil, err
	}
	return book, nil
}

func (s *Store) SetPluginOwners(book *PluginOwnersBook) error {
	if book == nil {
		book = &PluginOwnersBook{}
	}
	if err := validatePluginOwnersBook(book); err != nil {
		return err
	}
	raw, err := json.Marshal(book)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return setRuntimeMeta(s.w(), pluginOwnersKey, string(raw))
}

func (s *Store) FinalizeSetAsidePluginStored(pluginID, bucketID string, book *PluginOwnersBook) error {
	if pluginID == "" || bucketID == "" || pluginID == bucketID {
		return errors.New("set aside plugin stored data: distinct plugin id and bucket id are required")
	}
	if book == nil {
		return errors.New("set aside plugin stored data: ownership book is required")
	}
	if err := validatePluginOwnersBook(book); err != nil {
		return err
	}
	raw, err := json.Marshal(book)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE plugin_kv SET plugin_id = ? WHERE plugin_id = ?`, bucketID, pluginID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE plugin_memories SET plugin_id = ? WHERE plugin_id = ?`, bucketID, pluginID); err != nil {
		return err
	}
	if err := setRuntimeMeta(tx, pluginOwnersKey, string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) PluginHasPersistentStored(pluginID string) (bool, error) {
	if pluginID == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var exists bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM plugin_kv WHERE plugin_id = ? AND temp = 0)
		OR EXISTS(SELECT 1 FROM plugin_memories WHERE plugin_id = ? AND temp = 0)`, pluginID, pluginID).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func (s *Store) PluginReceiptIDs() ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT DISTINCT plugin_id FROM plugin_receipts ORDER BY plugin_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id != "" {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}
