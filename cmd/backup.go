// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// backupOptions 收集要打包的源路径。每项留空则跳过。
type backupOptions struct {
	OutPath      string
	MemoryDir    string
	HostsFile    string
	SkillsDir    string
	APIKeysFile  string
	CronFile     string
	JournalFile  string
	ExtraPaths   []string
	IncludeRoots []string // 解析后的实际打包根（绝对路径）
}

// restoreOptions 控制还原行为。
type restoreOptions struct {
	InPath     string
	TargetBase string // 非空时把所有还原路径重定向到 TargetBase 下（保留相对结构）
	Overwrite  bool   // 已存在的文件是否覆盖；false 时直接报错退出
}

// backupManifest 是写到 tar 内的 manifest.json，restore 时用来恢复绝对路径。
type backupManifest struct {
	Version    int               `json:"version"`
	CreatedAt  time.Time         `json:"created_at"`
	Components map[string]string `json:"components"`           // 逻辑名 -> 原始绝对路径
	Roots      []string          `json:"roots"`                // 所有打包根（绝对路径）
	Note       string            `json:"note,omitempty"`
}

const (
	manifestEntryName = "manifest.json"
	backupVersion     = 1
)

// newBackupCommand 构造 `kubelet-wuhrai backup` 子命令。
func newBackupCommand() *cobra.Command {
	opt := &backupOptions{}
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "把 memory / hosts / skills / api-keys / cron / journal 等运行时状态打包成 tar.gz",
		Long: `备份 kubelet-wuhrai 的本地状态目录与配置文件，方便整机迁移或定期归档。

至少要指定一个 --xxx 路径，否则什么都不会被打包。所有被打包的文件都以
原始的绝对路径保存到 archive 内（manifest.json 记录映射），restore 时
默认还原到同样的位置。`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBackup(opt)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opt.OutPath, "out", "", "输出文件路径，例如 backup-2026-05-09.tar.gz（必填）")
	f.StringVar(&opt.MemoryDir, "memory-dir", "", "记忆目录（MEMORY.md + daily/ + user_profile.md）")
	f.StringVar(&opt.HostsFile, "hosts-file", "", "主机清单 YAML 路径")
	f.StringVar(&opt.SkillsDir, "skills-dir", "", "技能定义目录")
	f.StringVar(&opt.APIKeysFile, "api-keys-file", "", "HTTP API Keys YAML 路径")
	f.StringVar(&opt.CronFile, "cron-file", "", "定时任务 YAML 路径")
	f.StringVar(&opt.JournalFile, "journal-file", "", "Journal trace 文件路径")
	f.StringSliceVar(&opt.ExtraPaths, "extra", nil, "额外要打包的文件或目录（可重复）")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

// newRestoreCommand 构造 `kubelet-wuhrai restore` 子命令。
func newRestoreCommand() *cobra.Command {
	opt := &restoreOptions{}
	cmd := &cobra.Command{
		Use:   "restore",
		Short: "从 backup 子命令产生的 tar.gz 恢复运行时状态",
		Long: `从 backup tar.gz 还原 kubelet-wuhrai 的本地状态。

默认还原到 manifest 中记录的原始绝对路径。如果新机器目录布局不同，
使用 --target-base 把所有路径重定向到指定根目录下（保留相对结构）。

为避免覆盖正在使用的状态：默认不覆盖已存在的文件；显式加 --overwrite 才允许覆盖。`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRestore(opt)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opt.InPath, "in", "", "输入 tar.gz 路径（必填）")
	f.StringVar(&opt.TargetBase, "target-base", "", "可选：把所有还原路径重定向到该目录下")
	f.BoolVar(&opt.Overwrite, "overwrite", false, "允许覆盖目标位置已存在的文件")
	_ = cmd.MarkFlagRequired("in")
	return cmd
}

// runBackup 执行打包。
func runBackup(opt *backupOptions) error {
	if opt.OutPath == "" {
		return fmt.Errorf("--out 必填")
	}

	manifest := backupManifest{
		Version:    backupVersion,
		CreatedAt:  time.Now().UTC(),
		Components: map[string]string{},
	}

	// 解析每个 component；缺失的输入直接跳过（但用 fmt 输出提示）。
	addComponent := func(name, path string) error {
		if path == "" {
			return nil
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("%s 路径无法转绝对路径 %s: %w", name, path, err)
		}
		if _, err := os.Stat(abs); err != nil {
			if os.IsNotExist(err) {
				fmt.Fprintf(os.Stderr, "[backup] 跳过不存在的 %s: %s\n", name, abs)
				return nil
			}
			return fmt.Errorf("访问 %s %s 失败: %w", name, abs, err)
		}
		manifest.Components[name] = abs
		opt.IncludeRoots = append(opt.IncludeRoots, abs)
		return nil
	}

	for _, c := range []struct{ name, path string }{
		{"memory", opt.MemoryDir},
		{"hosts", opt.HostsFile},
		{"skills", opt.SkillsDir},
		{"api_keys", opt.APIKeysFile},
		{"cron", opt.CronFile},
		{"journal", opt.JournalFile},
	} {
		if err := addComponent(c.name, c.path); err != nil {
			return err
		}
	}
	for i, ep := range opt.ExtraPaths {
		if err := addComponent(fmt.Sprintf("extra_%d", i), ep); err != nil {
			return err
		}
	}

	if len(opt.IncludeRoots) == 0 {
		return fmt.Errorf("没有任何路径需要备份；至少指定一个 --memory-dir / --hosts-file / --skills-dir / --api-keys-file / --cron-file / --journal-file / --extra")
	}
	manifest.Roots = append(manifest.Roots, opt.IncludeRoots...)

	// 创建输出文件 + gzip + tar 三层写入。
	if err := os.MkdirAll(filepath.Dir(opt.OutPath), 0o755); err != nil {
		return fmt.Errorf("创建 backup 输出目录失败: %w", err)
	}
	out, err := os.Create(opt.OutPath)
	if err != nil {
		return fmt.Errorf("创建 backup 文件失败 %s: %w", opt.OutPath, err)
	}
	defer out.Close()

	gw := gzip.NewWriter(out)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	// 先写 manifest，让 restore 能立刻读到映射。
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 manifest 失败: %w", err)
	}
	if err := writeTarBytes(tw, manifestEntryName, manifestBytes); err != nil {
		return fmt.Errorf("写 manifest 失败: %w", err)
	}

	// 再依次打包每个 root。entry name 用绝对路径去掉前导 / 的形式：
	// /etc/kubelet-wuhrai/memory -> etc/kubelet-wuhrai/memory
	for _, root := range opt.IncludeRoots {
		if err := tarAddPath(tw, root); err != nil {
			return fmt.Errorf("打包 %s 失败: %w", root, err)
		}
	}

	fmt.Fprintf(os.Stdout, "[backup] 已写出 %s，包含 %d 个 component\n", opt.OutPath, len(manifest.Components))
	for name, src := range manifest.Components {
		fmt.Fprintf(os.Stdout, "  - %s: %s\n", name, src)
	}
	return nil
}

// writeTarBytes 把一段字节作为单个 tar entry 写出。
func writeTarBytes(tw *tar.Writer, name string, data []byte) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o644,
		Size:    int64(len(data)),
		ModTime: time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// tarAddPath 把 root（文件或目录）递归写入 tar。
func tarAddPath(tw *tar.Writer, root string) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		// entry name = 去掉前导 / 的绝对路径，便于 restore 时还原。
		entryName := strings.TrimPrefix(path, "/")

		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = entryName
		// 保留软链接目标（如果有）。
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			hdr.Linkname = target
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}

// runRestore 解包并按 manifest 还原。
func runRestore(opt *restoreOptions) error {
	if opt.InPath == "" {
		return fmt.Errorf("--in 必填")
	}
	in, err := os.Open(opt.InPath)
	if err != nil {
		return fmt.Errorf("打开 backup 失败 %s: %w", opt.InPath, err)
	}
	defer in.Close()

	gr, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("gzip 解压失败: %w", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	var manifest *backupManifest
	restoredCount := 0

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读 tar entry 失败: %w", err)
		}

		if hdr.Name == manifestEntryName {
			data, err := io.ReadAll(tr)
			if err != nil {
				return fmt.Errorf("读 manifest 失败: %w", err)
			}
			var m backupManifest
			if err := json.Unmarshal(data, &m); err != nil {
				return fmt.Errorf("解析 manifest 失败: %w", err)
			}
			manifest = &m
			fmt.Fprintf(os.Stdout, "[restore] manifest version=%d created_at=%s components=%d\n",
				m.Version, m.CreatedAt.Format(time.RFC3339), len(m.Components))
			continue
		}

		// entry name 是去掉前导 / 的绝对路径。还原目标 = "/" + entry，可被 --target-base 重定向。
		dest := "/" + hdr.Name
		if opt.TargetBase != "" {
			dest = filepath.Join(opt.TargetBase, hdr.Name)
		}

		if err := restoreEntry(tr, hdr, dest, opt.Overwrite); err != nil {
			return fmt.Errorf("还原 %s 失败: %w", dest, err)
		}
		restoredCount++
	}

	if manifest == nil {
		return fmt.Errorf("backup 中缺少 manifest.json，可能不是本工具生成的归档")
	}
	fmt.Fprintf(os.Stdout, "[restore] 完成，共还原 %d 个 entry\n", restoredCount)
	return nil
}

func restoreEntry(tr *tar.Reader, hdr *tar.Header, dest string, overwrite bool) error {
	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(dest, os.FileMode(hdr.Mode))
	case tar.TypeSymlink:
		if _, err := os.Lstat(dest); err == nil {
			if !overwrite {
				return fmt.Errorf("symlink 目标已存在（加 --overwrite 允许覆盖）: %s", dest)
			}
			_ = os.Remove(dest)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return os.Symlink(hdr.Linkname, dest)
	case tar.TypeReg, tar.TypeRegA:
		if _, err := os.Stat(dest); err == nil && !overwrite {
			return fmt.Errorf("文件已存在（加 --overwrite 允许覆盖）: %s", dest)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(hdr.Mode))
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := io.Copy(f, tr); err != nil {
			return err
		}
		return nil
	default:
		// 其他类型（设备文件、FIFO 等）不在备份范围。
		return nil
	}
}
