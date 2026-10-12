// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package ssh

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/pkg/sftp"
	"k8s.io/klog/v2"
)

// SFTPClient 是对 github.com/pkg/sftp.Client 的薄包装。
// 它自带 underlying SSH client 的清理逻辑（来自连接池）。
type SFTPClient struct {
	pool    *Pool
	host    *HostConfig
	client  *sftp.Client
}

// NewSFTPClient 通过 Pool 借一个 SSH 连接，叠加 SFTP subsystem。
// 注意：使用完一定要 Close()。
func NewSFTPClient(ctx context.Context, pool *Pool, host *HostConfig) (*SFTPClient, error) {
	if pool == nil {
		return nil, fmt.Errorf("ssh pool is nil")
	}
	sshClient, err := pool.Get(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("borrow ssh client: %w", err)
	}
	// 一些较老的服务器需要 NewClientPipe；NewClient 用默认 subsystem。
	c, err := sftp.NewClient(sshClient)
	if err != nil {
		return nil, fmt.Errorf("open sftp subsystem: %w", err)
	}
	return &SFTPClient{pool: pool, host: host, client: c}, nil
}

// Close 释放 SFTP session（底层 SSH 连接由 pool 复用）。
func (s *SFTPClient) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

// Upload 将本地 localPath 上传到远端 remotePath。
// 自动 mkdir -p 远端父目录。若 mode > 0 则 chmod。
// 大文件会流式拷贝，不在内存里堆积。
func (s *SFTPClient) Upload(localPath, remotePath string, mode os.FileMode) (int64, error) {
	if s == nil || s.client == nil {
		return 0, fmt.Errorf("sftp client is nil")
	}
	lf, err := os.Open(localPath)
	if err != nil {
		return 0, fmt.Errorf("open local %s: %w", localPath, err)
	}
	defer lf.Close()

	// 远端 mkdir -p
	if dir := filepath.Dir(remotePath); dir != "" && dir != "." && dir != "/" {
		if err := s.MkdirAll(dir); err != nil {
			return 0, fmt.Errorf("mkdir remote dir %s: %w", dir, err)
		}
	}

	rf, err := s.client.Create(remotePath)
	if err != nil {
		return 0, fmt.Errorf("create remote %s: %w", remotePath, err)
	}
	defer rf.Close()

	n, err := io.Copy(rf, lf)
	if err != nil {
		return n, fmt.Errorf("copy to %s: %w", remotePath, err)
	}
	if mode != 0 {
		if err := s.client.Chmod(remotePath, mode); err != nil {
			klog.Warningf("[sftp] chmod %s -> %o failed: %v", remotePath, mode, err)
		}
	}
	klog.V(2).Infof("[sftp] uploaded %s -> %s (%d bytes)", localPath, remotePath, n)
	return n, nil
}

// Download 把远端 remotePath 下载到本地 localPath。
// 自动 mkdir -p 本地父目录。
func (s *SFTPClient) Download(remotePath, localPath string) (int64, error) {
	if s == nil || s.client == nil {
		return 0, fmt.Errorf("sftp client is nil")
	}
	if dir := filepath.Dir(localPath); dir != "" && dir != "." && dir != "/" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return 0, fmt.Errorf("mkdir local dir %s: %w", dir, err)
		}
	}

	rf, err := s.client.Open(remotePath)
	if err != nil {
		return 0, fmt.Errorf("open remote %s: %w", remotePath, err)
	}
	defer rf.Close()

	lf, err := os.Create(localPath)
	if err != nil {
		return 0, fmt.Errorf("create local %s: %w", localPath, err)
	}
	defer lf.Close()

	n, err := io.Copy(lf, rf)
	if err != nil {
		return n, fmt.Errorf("copy from %s: %w", remotePath, err)
	}
	klog.V(2).Infof("[sftp] downloaded %s -> %s (%d bytes)", remotePath, localPath, n)
	return n, nil
}

// MkdirAll 递归创建远端目录（sftp 协议无原生 -p，需要手动逐级建）。
func (s *SFTPClient) MkdirAll(remoteDir string) error {
	if s == nil || s.client == nil {
		return fmt.Errorf("sftp client is nil")
	}
	// 已存在 -> 直接 ok
	if info, err := s.client.Stat(remoteDir); err == nil {
		if info.IsDir() {
			return nil
		}
		return fmt.Errorf("remote path %s exists but is not a directory", remoteDir)
	}
	// 先递归处理父目录
	parent := filepath.Dir(remoteDir)
	if parent != remoteDir && parent != "." && parent != "/" {
		if err := s.MkdirAll(parent); err != nil {
			return err
		}
	}
	if err := s.client.Mkdir(remoteDir); err != nil {
		// 并发场景下可能已被其他流程建出来；再 Stat 一遍判定
		if info, statErr := s.client.Stat(remoteDir); statErr == nil && info.IsDir() {
			return nil
		}
		return fmt.Errorf("mkdir %s: %w", remoteDir, err)
	}
	return nil
}

// StatRemote 远端文件/目录元数据。
func (s *SFTPClient) StatRemote(remotePath string) (os.FileInfo, error) {
	if s == nil || s.client == nil {
		return nil, fmt.Errorf("sftp client is nil")
	}
	return s.client.Stat(remotePath)
}
