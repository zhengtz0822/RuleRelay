package receiver

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type store struct {
	db   *sql.DB
	aead cipher.AEAD
	dir  string
}

func randomHex(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func openStore(dir string) (*store, error) {
	if err := secureDirectory(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "receiver.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	// An exclusive writer prevents two daemons from serving stale permissions.
	if _, err = db.Exec(`PRAGMA locking_mode=EXCLUSIVE;
 CREATE TABLE IF NOT EXISTS settings(id INTEGER PRIMARY KEY CHECK(id=1), data BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY, at INTEGER, kind TEXT, peer TEXT, detail TEXT, up INTEGER, down INTEGER);`); err != nil {
		db.Close()
		return nil, fmt.Errorf("打开数据库失败，请检查目录权限和其他接收端实例。%w", err)
	}
	keyFile := filepath.Join(dir, "receiver.key")
	key, err := os.ReadFile(keyFile)
	if os.IsNotExist(err) {
		var count int
		if err = db.QueryRow("SELECT COUNT(*) FROM settings").Scan(&count); err != nil || count != 0 {
			db.Close()
			return nil, errors.New("接收端密钥缺失，请恢复 receiver.key")
		}
		key = make([]byte, 32)
		rand.Read(key)
		err = os.WriteFile(keyFile, key, 0600)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		db.Close()
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &store{db, seal, dir}, nil
}
func (s *store) load() (state, error) {
	var st state
	var b []byte
	if err := s.db.QueryRow("SELECT data FROM settings WHERE id=1").Scan(&b); err != nil {
		return st, err
	}
	data, err := s.aead.Open(nil, nil, b, nil)
	if err != nil {
		return st, errors.New("无法读取配置，请检查 receiver.key 和数据库是否配套")
	}
	err = json.Unmarshal(data, &st)
	return st, err
}
func (s *store) save(st state) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT OR REPLACE INTO settings VALUES(1,?)", s.aead.Seal(nil, nil, b, nil))
	return err
}

type event struct {
	At     int64  `json:"at"`
	Kind   string `json:"kind"`
	Peer   string `json:"peer"`
	Detail string `json:"detail"`
	Up     int64  `json:"up"`
	Down   int64  `json:"down"`
}

func (s *store) record(e event) error {
	result, err := s.db.Exec("INSERT INTO events(at,kind,peer,detail,up,down) VALUES(?,?,?,?,?,?)", e.At, e.Kind, e.Peer, e.Detail, e.Up, e.Down)
	if err != nil {
		return err
	}
	if id, _ := result.LastInsertId(); id%100 == 0 {
		_, err = s.db.Exec("DELETE FROM events WHERE id<=?", id-5000)
	}
	return err
}
func (s *store) recent() ([]event, error) {
	rows, err := s.db.Query("SELECT at,kind,peer,detail,up,down FROM events ORDER BY id DESC LIMIT 300")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []event{}
	for rows.Next() {
		var e event
		if err = rows.Scan(&e.At, &e.Kind, &e.Peer, &e.Detail, &e.Up, &e.Down); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
}
func now() int64 { return time.Now().Unix() }
