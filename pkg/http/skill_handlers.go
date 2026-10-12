package http

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/gorilla/mux"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"k8s.io/klog/v2"
)

// SkillResponse 技能信息响应
type SkillResponse struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Category    string                 `json:"category"`
	Parameters  []tools.SkillParameter `json:"parameters"`
	Executor    tools.SkillExecutor    `json:"executor"`
	Tags        []string               `json:"tags"`
	IsBuiltin   bool                   `json:"isBuiltin"`
}

// listSkillsHandler GET /api/skills — 列出所有技能（内置 + 文件加载）
func (s *Server) listSkillsHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("[Skills API] 获取技能列表")

	skills := make([]SkillResponse, 0, len(tools.BuiltinSkills)+len(s.fileSkills))

	for _, skill := range tools.BuiltinSkills {
		skills = append(skills, SkillResponse{
			Name:        skill.Name,
			Description: skill.Description,
			Category:    skill.Category,
			Parameters:  skill.Parameters,
			Executor:    skill.Executor,
			Tags:        skill.Tags,
			IsBuiltin:   true,
		})
	}

	for _, skill := range s.fileSkills {
		skills = append(skills, SkillResponse{
			Name:        skill.Name,
			Description: skill.Description,
			Category:    skill.Category,
			Parameters:  skill.Parameters,
			Executor:    skill.Executor,
			Tags:        skill.Tags,
			IsBuiltin:   false,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    skills,
		"total":   len(skills),
	})
}

// getSkillHandler GET /api/skills/{name} — 获取单个技能详情
func (s *Server) getSkillHandler(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	name := vars["name"]

	klog.V(2).Infof("[Skills API] 获取技能详情: %s", name)

	// 搜索内置技能和文件技能
	allSkills := make([]tools.SkillConfig, 0, len(tools.BuiltinSkills)+len(s.fileSkills))
	allSkills = append(allSkills, tools.BuiltinSkills...)
	allSkills = append(allSkills, s.fileSkills...)

	for _, skill := range allSkills {
		if skill.Name == name {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": true,
				"data": SkillResponse{
					Name:        skill.Name,
					Description: skill.Description,
					Category:    skill.Category,
					Parameters:  skill.Parameters,
					Executor:    skill.Executor,
					Tags:        skill.Tags,
					IsBuiltin:   skill.IsBuiltin,
				},
			})
			return
		}
	}

	w.WriteHeader(http.StatusNotFound)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": false,
		"error":   fmt.Sprintf("技能 %q 不存在", name),
	})
}

// validateSkillHandler POST /api/skills/validate — 验证技能配置是否合法
func (s *Server) validateSkillHandler(w http.ResponseWriter, r *http.Request) {
	var skillConfig tools.SkillConfig
	if err := json.NewDecoder(r.Body).Decode(&skillConfig); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("请求体解析失败: %v", err),
		})
		return
	}

	klog.V(2).Infof("[Skills API] 验证技能配置: %s", skillConfig.Name)

	// 尝试创建 SkillTool 来验证配置
	_, err := tools.NewSkillTool(skillConfig)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"valid":   false,
			"error":   err.Error(),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"valid":   true,
		"message": "技能配置验证通过",
	})
}

// testSkillHandler POST /api/skills/test — 测试执行技能
func (s *Server) testSkillHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Skill      tools.SkillConfig      `json:"skill"`
		Args       map[string]interface{} `json:"args"`
		HostConfig *SSHHostConfig         `json:"hostConfig,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("请求体解析失败: %v", err),
		})
		return
	}

	klog.V(2).Infof("[Skills API] 测试技能: %s, args=%v", req.Skill.Name, req.Args)

	// 创建 SkillTool
	skillTool, err := tools.NewSkillTool(req.Skill)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("技能配置无效: %v", err),
		})
		return
	}

	// 构建 context
	ctx := r.Context()
	var hostConfig *ssh.HostConfig
	if req.HostConfig != nil {
		hostConfig = &ssh.HostConfig{
			ID:       req.HostConfig.ID,
			Name:     req.HostConfig.Name,
			IP:       req.HostConfig.IP,
			Port:     req.HostConfig.Port,
			Username: req.HostConfig.Username,
			Password: req.HostConfig.Password,
			KeyPath:  req.HostConfig.KeyPath,
			AuthType: req.HostConfig.AuthType,
		}
	}
	ctx = tools.WithContextValues(ctx, hostConfig, s.sshPool)

	// 执行技能
	result, err := skillTool.Run(ctx, req.Args)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    result,
	})
}
