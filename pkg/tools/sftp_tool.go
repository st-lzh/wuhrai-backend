// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
)

const SFTPToolName = "sftp_transfer"

func init() {
	RegisterTool(NewSFTPTool())
}

// SFTPTool 通过 SFTP 协议在远程主机和本地之间传输文件。
//
// 关键约束（出于生产安全 + 复用现有 inventory 设计）：
//   - 仅支持 inventory 中已登记的主机；不接受裸 host/key 参数（避免 LLM 凭空指定凭据）
//   - 上传方向：本地路径必须位于 work_dir 内（沙箱）；远端路径自由
//   - 下载方向：远端路径自由；本地路径必须落到 work_dir 内
//   - 单文件传输；要批量请走 host_fanout + rsync
type SFTPTool struct{}

func NewSFTPTool() *SFTPTool { return &SFTPTool{} }

func (t *SFTPTool) Name() string { return SFTPToolName }

func (t *SFTPTool) Description() string {
	return "通过 SFTP 在远程主机和本地工作目录之间传输单个文件。" +
		"action=upload 把本地文件推到远端；action=download 把远端文件拉到本地。" +
		"主机必须存在于 inventory 中（通过 host 名称匹配）。" +
		"本地路径必须位于 work_dir 内；远端路径自由。"
}

func (t *SFTPTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        SFTPToolName,
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type:     gollm.TypeObject,
			Required: []string{"action", "host", "local", "remote"},
			Properties: map[string]*gollm.Schema{
				"action": {Type: gollm.TypeString, Description: "传输方向，只允许 upload 或 download"},
				"host":   {Type: gollm.TypeString, Description: "inventory 中主机的 name（支持模糊匹配）"},
				"local":  {Type: gollm.TypeString, Description: "本地路径（相对 work_dir 或绝对 work_dir 子路径）"},
				"remote": {Type: gollm.TypeString, Description: "远端路径"},
				"mode":   {Type: gollm.TypeString, Description: "可选：上传后的远端权限，八进制如 0755；不写则保持默认"},
			},
		},
	}
}

func (t *SFTPTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }

func (t *SFTPTool) CheckModifiesResource(args map[string]any) string {
	if a, _ := args["action"].(string); a == "download" {
		return "no"
	}
	return "yes"
}

// SFTPResult 是 sftp_transfer 工具的返回值。
type SFTPResult struct {
	Action     string `json:"action"`
	Host       string `json:"host"`
	Local      string `json:"local"`
	Remote     string `json:"remote"`
	Bytes      int64  `json:"bytes"`
	Mode       string `json:"mode,omitempty"`
	OK         bool   `json:"ok"`
	Message    string `json:"message,omitempty"`
}

func (t *SFTPTool) Run(ctx context.Context, args map[string]any) (any, error) {
	action, _ := args["action"].(string)
	hostName, _ := args["host"].(string)
	local, _ := args["local"].(string)
	remote, _ := args["remote"].(string)
	modeStr, _ := args["mode"].(string)

	if action != "upload" && action != "download" {
		return nil, fmt.Errorf("action 必须为 upload 或 download，收到 %q", action)
	}
	if strings.TrimSpace(hostName) == "" || strings.TrimSpace(local) == "" || strings.TrimSpace(remote) == "" {
		return nil, fmt.Errorf("host/local/remote 都不能为空")
	}

	inv, _ := ctx.Value(InventoryKey).(*hosts.Inventory)
	if inv == nil {
		return nil, fmt.Errorf("sftp_transfer 不可用：context 中无主机清单")
	}
	pool, _ := ctx.Value(SSHPoolKey).(*ssh.Pool)
	if pool == nil {
		return nil, fmt.Errorf("sftp_transfer 不可用：context 中无 SSH 连接池")
	}

	entry := inv.FindByName(hostName)
	if entry == nil {
		return nil, fmt.Errorf("inventory 中找不到主机 %q", hostName)
	}
	hostCfg, err := inv.ResolveSSHHostConfig(*entry)
	if err != nil {
		return nil, fmt.Errorf("解析主机 %s 的 SSH 配置失败: %w", entry.Name, err)
	}

	workDir, _ := ctx.Value(WorkDirKey).(string)
	if workDir == "" {
		workDir = "/tmp"
	}
	absLocal, err := resolveSandboxedLocal(workDir, local)
	if err != nil {
		return nil, err
	}

	var mode os.FileMode
	if modeStr != "" {
		v, err := strconv.ParseUint(strings.TrimPrefix(modeStr, "0"), 8, 32)
		if err != nil {
			return nil, fmt.Errorf("非法 mode %q: %w", modeStr, err)
		}
		mode = os.FileMode(v)
	}

	client, err := ssh.NewSFTPClient(ctx, pool, hostCfg)
	if err != nil {
		return nil, fmt.Errorf("打开 SFTP 通道失败: %w", err)
	}
	defer client.Close()

	res := &SFTPResult{
		Action: action,
		Host:   entry.Name,
		Local:  absLocal,
		Remote: remote,
		Mode:   modeStr,
	}

	switch action {
	case "upload":
		// 上传前必须确认本地文件存在；避免悄悄上传空文件。
		info, err := os.Stat(absLocal)
		if err != nil {
			return nil, fmt.Errorf("本地文件 %s 不可读: %w", absLocal, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("local %s 是目录；本工具只支持单文件传输", absLocal)
		}
		n, err := client.Upload(absLocal, remote, mode)
		res.Bytes = n
		if err != nil {
			res.Message = err.Error()
			return res, err
		}
		res.OK = true
		res.Message = fmt.Sprintf("uploaded %d bytes to %s:%s", n, entry.Name, remote)

	case "download":
		n, err := client.Download(remote, absLocal)
		res.Bytes = n
		if err != nil {
			res.Message = err.Error()
			return res, err
		}
		res.OK = true
		res.Message = fmt.Sprintf("downloaded %d bytes from %s:%s", n, entry.Name, remote)
	}
	return res, nil
}

// resolveSandboxedLocal 把 local 路径解析到 work_dir 内，避免 LLM 越权读写其他目录。
// 接受三种输入：
//   - 相对路径 "tmp/out.log"          -> filepath.Join(workDir, "tmp/out.log")
//   - 绝对 work_dir 子路径             -> 必须在 workDir 子树内，否则报错
//   - 包含 ".." 的相对路径但解析后仍在 workDir 内 -> 允许
func resolveSandboxedLocal(workDir, local string) (string, error) {
	var abs string
	if filepath.IsAbs(local) {
		abs = filepath.Clean(local)
	} else {
		abs = filepath.Clean(filepath.Join(workDir, local))
	}
	cleanedWork := filepath.Clean(workDir)
	rel, err := filepath.Rel(cleanedWork, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("local 路径 %q 必须位于 work_dir (%s) 内", local, workDir)
	}
	return abs, nil
}
