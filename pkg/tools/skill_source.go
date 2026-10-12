// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"k8s.io/klog/v2"
)

// SkillSource 描述 skill 来源解析后的本地目录。
//
// LocalDir 是最终用于 LoadSkillsFromDir 的路径。Git 模式下指向 clone 缓存的子目录。
type SkillSource struct {
	Raw      string // 原始 source 字符串
	LocalDir string // 解析后的本地目录
	IsGit    bool   // 是否走了 git clone/pull 路径
	Ref      string // git ref（branch/tag/commit），非 git 模式为空
}

const (
	// gitPrefixHTTPS / gitPrefixSSH / gitPrefixHTTP 是 source 字符串的前缀，
	// 命中其一表示走 git clone/pull 而不是本地目录。
	gitPrefixHTTPS = "git+https://"
	gitPrefixSSH   = "git+ssh://"
	gitPrefixHTTP  = "git+http://"

	defaultGitRef = "main"

	// gitOpTimeout 是单次 git 子进程的硬超时，避免凭据弹窗或网络挂死阻塞启动。
	gitOpTimeout = 90 * time.Second
)

// IsGitSource 判断 source 字符串是否要求走 git 模式。
func IsGitSource(source string) bool {
	s := strings.TrimSpace(source)
	return strings.HasPrefix(s, gitPrefixHTTPS) ||
		strings.HasPrefix(s, gitPrefixSSH) ||
		strings.HasPrefix(s, gitPrefixHTTP)
}

// ResolveSkillSource 把 source 字符串解析为本地目录。
//
//   - 空字符串：返回 nil，让调用方走 fallback（如 --skills-dir）
//   - git+https/ssh/http://...[?ref=&path=]：在 cacheDir 下 clone/pull，返回缓存子目录
//   - 其他：当作本地路径，仅做存在性校验后原样返回
//
// cacheDir 为空时使用 $HOME/.cache/kubelet-wuhrai/skills 作为默认缓存根目录。
func ResolveSkillSource(source, cacheDir string) (*SkillSource, error) {
	src := strings.TrimSpace(source)
	if src == "" {
		return nil, nil
	}

	if !IsGitSource(src) {
		// 本地路径分支：去掉可能的 file:// 前缀，校验目录存在。
		path := strings.TrimPrefix(src, "file://")
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("skill source 本地路径不可用 %s: %w", path, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("skill source 不是目录: %s", path)
		}
		return &SkillSource{Raw: src, LocalDir: path}, nil
	}

	cleanURL, ref, subPath, err := parseGitSkillSource(src)
	if err != nil {
		return nil, err
	}

	root, err := resolveCacheRoot(cacheDir)
	if err != nil {
		return nil, err
	}

	// 缓存键固定到 (URL + ref) 上：同一个仓库的不同分支可以共存而不互相污染。
	key := cacheKey(cleanURL, ref)
	cloneDir := filepath.Join(root, key)

	if err := ensureGitClone(cloneDir, cleanURL, ref); err != nil {
		return nil, err
	}

	finalDir := cloneDir
	if subPath != "" {
		finalDir = filepath.Join(cloneDir, subPath)
		if info, err := os.Stat(finalDir); err != nil {
			return nil, fmt.Errorf("skill source 子路径不存在 %s: %w", finalDir, err)
		} else if !info.IsDir() {
			return nil, fmt.Errorf("skill source 子路径不是目录: %s", finalDir)
		}
	}

	klog.Infof("[SkillSource] git 模式已就绪：url=%s ref=%s dir=%s", cleanURL, ref, finalDir)
	return &SkillSource{Raw: src, LocalDir: finalDir, IsGit: true, Ref: ref}, nil
}

// parseGitSkillSource 把 git+xxx 的 source 拆成 clone URL、ref、子路径。
func parseGitSkillSource(src string) (cleanURL, ref, subPath string, err error) {
	// 去掉 git+ 前缀，剩下的就是 git clone 接受的 URL（含可能的 query）。
	withoutPrefix := strings.TrimPrefix(src, "git+")

	u, parseErr := url.Parse(withoutPrefix)
	if parseErr != nil {
		return "", "", "", fmt.Errorf("解析 skill git URL 失败 %s: %w", src, parseErr)
	}

	q := u.Query()
	ref = strings.TrimSpace(q.Get("ref"))
	if ref == "" {
		ref = defaultGitRef
	}
	subPath = strings.Trim(strings.TrimSpace(q.Get("path")), "/")

	// 拼回不含 query/fragment 的 URL 给 git clone 使用。
	clean := *u
	clean.RawQuery = ""
	clean.Fragment = ""
	cleanURL = clean.String()
	if cleanURL == "" {
		return "", "", "", fmt.Errorf("skill git URL 解析后为空: %s", src)
	}
	return cleanURL, ref, subPath, nil
}

func resolveCacheRoot(cacheDir string) (string, error) {
	if cacheDir != "" {
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			return "", fmt.Errorf("创建 skill 缓存目录失败 %s: %w", cacheDir, err)
		}
		return cacheDir, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法定位 HOME 目录用于 skill 缓存: %w", err)
	}
	root := filepath.Join(home, ".cache", "kubelet-wuhrai", "skills")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("创建默认 skill 缓存目录失败 %s: %w", root, err)
	}
	return root, nil
}

func cacheKey(cleanURL, ref string) string {
	sum := sha256.Sum256([]byte(cleanURL + "@" + ref))
	return hex.EncodeToString(sum[:])[:16]
}

// ensureGitClone：clone 不存在的仓库，或对已存在的仓库做一次 fetch + reset --hard。
func ensureGitClone(cloneDir, cleanURL, ref string) error {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("未找到 git 命令，无法解析 skill git source: %w", err)
	}

	if _, err := os.Stat(filepath.Join(cloneDir, ".git")); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("访问 skill clone 目录失败 %s: %w", cloneDir, err)
		}
		// 全新 clone：先确保父目录存在，再 shallow clone 指定 ref。
		if err := os.MkdirAll(filepath.Dir(cloneDir), 0o755); err != nil {
			return fmt.Errorf("准备 skill clone 父目录失败: %w", err)
		}
		klog.Infof("[SkillSource] git clone %s ref=%s -> %s", cleanURL, ref, cloneDir)
		args := []string{"clone", "--depth", "1", "--branch", ref, cleanURL, cloneDir}
		if err := runGit(gitPath, "", args...); err != nil {
			// 如果 ref 是 commit SHA，--branch 会失败；fallback：clone 默认分支再 checkout。
			klog.Warningf("[SkillSource] 浅 clone --branch 失败（可能 ref 是 commit），尝试默认 clone 后 checkout: %v", err)
			_ = os.RemoveAll(cloneDir)
			if err := runGit(gitPath, "", "clone", cleanURL, cloneDir); err != nil {
				return fmt.Errorf("git clone 失败: %w", err)
			}
			if err := runGit(gitPath, cloneDir, "checkout", "--detach", ref); err != nil {
				return fmt.Errorf("git checkout %s 失败: %w", ref, err)
			}
		}
		return nil
	}

	// 已存在：fetch + reset，保证本地状态与 remote ref 完全一致（覆盖任何本地修改）。
	klog.Infof("[SkillSource] git fetch %s ref=%s in %s", cleanURL, ref, cloneDir)
	if err := runGit(gitPath, cloneDir, "fetch", "--depth", "1", "origin", ref); err != nil {
		return fmt.Errorf("git fetch 失败: %w", err)
	}
	if err := runGit(gitPath, cloneDir, "reset", "--hard", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("git reset --hard FETCH_HEAD 失败: %w", err)
	}
	return nil
}

func runGit(gitPath, cwd string, args ...string) error {
	ctxCmd := exec.Command(gitPath, args...)
	ctxCmd.Dir = cwd
	// 关掉交互式凭据提示：CI / 服务模式下不应该卡在密码输入上。
	ctxCmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=true",
	)

	done := make(chan error, 1)
	go func() {
		out, err := ctxCmd.CombinedOutput()
		if err != nil {
			done <- fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		return err
	case <-time.After(gitOpTimeout):
		_ = ctxCmd.Process.Kill()
		return fmt.Errorf("git %s 超时（%s）", strings.Join(args, " "), gitOpTimeout)
	}
}
