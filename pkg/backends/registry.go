package backends

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/esrrhs/divvy/pkg/agent"
)

// Factory builds a driver for a profile.
type Factory func(Profile) (Driver, error)

// AutoOrder is the adapter-level selection priority. It belongs here, not in
// the upper layer, so server/UI never hardcode concrete app names.
var autoPriority = []string{"workbuddy", "trae", "dumate", "minimax", "qoder", "doubao"}

var _ agent.Supervisor = (*Registry)(nil)

// Registry holds profiles and lazily built drivers.
type Registry struct {
	mu        sync.Mutex
	profiles  map[string]Profile
	factories map[string]Factory
	drivers   map[string]Driver
}

// NewRegistry builds a registry from profiles (nil means DefaultProfiles)
// and per-kind factories.
func NewRegistry(profiles []Profile, factories map[string]Factory) *Registry {
	if profiles == nil {
		profiles = DefaultProfiles()
	}
	r := &Registry{
		profiles:  map[string]Profile{},
		factories: map[string]Factory{},
		drivers:   map[string]Driver{},
	}
	for k, f := range factories {
		if f != nil {
			r.factories[k] = f
		}
	}
	for _, p := range profiles {
		p = p.Normalize()
		if p.Name == "" {
			continue
		}
		r.profiles[p.Name] = p
	}
	return r
}

// NewRegistryFromDir is the convenience used by the CLI: built-in profiles
// plus an optional <dataDir>/backends.json override file.
func NewRegistryFromDir(dataDir string, factories map[string]Factory) (*Registry, error) {
	overrides, err := LoadProfilesFile(filepath.Join(dataDir, "backends.json"))
	if err != nil {
		return nil, err
	}
	return NewRegistry(MergeProfiles(DefaultProfiles(), overrides), factories), nil
}

// RegisterFactory installs or replaces the builder for a driver kind.
func (r *Registry) RegisterFactory(kind string, f Factory) {
	if r == nil || f == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[strings.ToLower(strings.TrimSpace(kind))] = f
	for name, profile := range r.profiles {
		if profile.Kind == strings.ToLower(strings.TrimSpace(kind)) {
			delete(r.drivers, name)
		}
	}
}

// Profile returns the normalized profile for a backend name.
func (r *Registry) Profile(name string) (Profile, bool) {
	if r == nil {
		return Profile{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.profiles[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// Has reports whether a backend is registered.
func (r *Registry) Has(name string) bool {
	_, ok := r.Profile(name)
	return ok
}

// Names returns registered backend names sorted.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.profiles))
	for name := range r.profiles {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// AutoOrder returns the adapter-defined priority followed by any extra
// registered agents in name order.
func (r *Registry) AutoOrder() []string {
	if r == nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(autoPriority)+4)
	for _, name := range autoPriority {
		if r.Has(name) && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, name := range r.Names() {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// Executor exposes a virtual agent without revealing the concrete profile.
func (r *Registry) Executor(name string) (agent.Executor, error) {
	return r.Driver(name)
}

// List returns every backend with availability. The availability probe is
// intentionally shallow: it reports platform/driver readiness, not whether
// the app currently has a window.
func (r *Registry) List(ctx context.Context) []agent.Info {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	names := make([]string, 0, len(r.profiles))
	for name := range r.profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	r.mu.Unlock()
	out := make([]agent.Info, 0, len(names))
	for _, name := range names {
		p, _ := r.Profile(name)
		info := agent.Info{
			Name:       name,
			Available:  true,
			Launchable: firstLaunchPath(p) != "",
		}
		if d, err := r.Driver(name); err != nil {
			info.Available = false
			info.Reason = err.Error()
		} else {
			if _, ok := d.(agent.Checkiner); ok {
				info.Checkin = true
			}
			if err := d.Available(ctx); err != nil {
				info.Available = false
				info.Reason = err.Error()
			}
		}
		out = append(out, info)
	}
	return out
}

// Driver returns (and caches) the driver for a backend name.
func (r *Registry) Driver(name string) (Driver, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: no backend registry", ErrUnavailable)
	}
	name = strings.ToLower(strings.TrimSpace(name))
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.drivers[name]; ok {
		return d, nil
	}
	p, ok := r.profiles[name]
	if !ok {
		return nil, fmt.Errorf("%w: unknown backend %q", ErrUnavailable, name)
	}
	f, ok := r.factories[p.Kind]
	if !ok {
		return nil, fmt.Errorf("%w: backend %q needs driver kind %q, which is not available on this platform/build", ErrUnavailable, name, p.Kind)
	}
	d, err := f(p)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUnavailable, name, err)
	}
	r.drivers[name] = d
	return d, nil
}

// DefaultProfiles are the shipped descriptions. Executable paths are common
// install locations; a backends.json override can replace any field.
func DefaultProfiles() []Profile {
	return []Profile{
		{
			Name:         "qoder",
			Kind:         "gui",
			ProcessNames: []string{"Qoder CN", "Qoder", "qoder"},
			WindowTitle:  `(?i)qoder`,
			Launch: []string{
				`%LOCALAPPDATA%\Programs\Qoder CN\Qoder CN.exe`,
				`%PROGRAMFILES%\Qoder CN\Qoder CN.exe`,
				`%LOCALAPPDATA%\Programs\Qoder\Qoder.exe`,
				`%PROGRAMFILES%\Qoder\Qoder.exe`,
				`/Applications/Qoder.app/Contents/MacOS/Qoder`,
				`$HOME/Applications/Qoder.app/Contents/MacOS/Qoder`,
			},
			Input: InputProfile{Strategy: "auto", ClickX: 0.5, ClickY: 0.88},
			// GUI setup uses UIA name regexes. Defaults are best-effort for
			// Qoder CN; override in backends.json after probing the real tree.
			Setup: &SetupProfile{
				NewTaskText:          `^(新对话|新建对话|New Chat)$`,
				WorkspaceButtonText:  `^(打开文件夹|Open Folder|打开工作区|选择文件夹)$`,
				WorkspaceOption:      `^(打开文件夹|Open Folder|添加文件夹|Add Folder)$`,
				PermissionButtonText: `^(权限|自动运行|Auto-?run|Agent 权限)$`,
				PermissionFull:       `^(完全访问|始终允许|Always Allow|Always)$`,
			},
		},
		{
			Name:         "workbuddy",
			Kind:         "cdp",
			ProcessNames: []string{"WorkBuddy-app", "WorkBuddy", "Work Buddy", "workbuddy"},
			WindowTitle:  `(?i)work\s*buddy`,
			Launch: []string{
				`D:\Program Files\wb\WorkBuddy\WorkBuddy.exe`,
				`%PROGRAMFILES%\WorkBuddy\WorkBuddy.exe`,
				`%LOCALAPPDATA%\Programs\WorkBuddy\WorkBuddy.exe`,
				`/Applications/WorkBuddy.app/Contents/MacOS/Electron`,
				`$HOME/Applications/WorkBuddy.app/Contents/MacOS/Electron`,
			},
			LaunchArgs: []string{"--remote-debugging-port=9223"},
			CDP: CDPProfile{
				RestartIfRunning: true,
				Port:             9223,
				Composer:         `[contenteditable="true"]`,
				SendButton:       `button[aria-label="发送"]`,
				Assistant:        `.cr-markdown`,
				ReplyRoot:        `[data-assistant-content="true"]`,
				ReplyWidget:      `iframe.cr-widget-iframe`,
				EditorInput:      true,
				Setup: &SetupProfile{
					NewTaskButton:    `button[aria-label="新建任务"]`,
					WorkspaceButton:  `button.cr-workspace-picker`,
					WorkspaceOption:  `^选择本地文件夹$`,
					PermissionButton: `button.cr-permission-setting`,
					PermissionFull:   `^允许完全访问$`,
				},
			},
			Input: InputProfile{Strategy: "auto", ClickX: 0.5, ClickY: 0.88},
			// The daily reward bubble labels its claim button 立即领取 rather
			// than 签到, and it pops up ~80s after launch then auto-hides, so
			// the click poll has to outlast that delay.
			Checkin: CheckinProfile{Pattern: `^(立即领取|领取奖励|领取今日|签到|打卡)$`, HoldSeconds: 6, ClickWaitSeconds: 150},
		},
		{
			Name:         "trae",
			Kind:         "cdp",
			ProcessNames: []string{"Trae CN", "Trae", "trae"},
			WindowTitle:  `(?i)trae`,
			Launch: []string{
				`%LOCALAPPDATA%\Programs\Trae CN\Trae CN.exe`,
				`%PROGRAMFILES%\Trae CN\Trae CN.exe`,
				`/Applications/Trae CN.app/Contents/MacOS/Electron`,
				`/Applications/Trae.app/Contents/MacOS/Electron`,
				`$HOME/Applications/Trae CN.app/Contents/MacOS/Electron`,
			},
			LaunchArgs: []string{"--remote-debugging-port=9224"},
			CDP: CDPProfile{
				RestartIfRunning: true,
				Port:             9224,
				TargetURL:        `solo-lite\.html`,
				Composer:         `[class*="chat-input-v2-input-box-editable"]`,
				SendButton:       "",
				SubmitKey:        "Enter",
				Assistant:        `[class*="core-finish-card__summary"]`,
				NewChatButton:    `button[aria-label="新建任务"]`,
				ReplaceDraft:     true,
				Setup: &SetupProfile{
					NewTaskButton:       `button[aria-label="新建任务"]`,
					WorkspaceButton:     `button[aria-label="选择工作目录"]`,
					WorkspaceOption:     `^创建项目$`,
					WorkspaceInput:      `input[placeholder="输入项目名称"]`,
					WorkspacePickButton: `^去添加$`,
					WorkspaceConfirm:    `^创建项目$`,
					PermissionButton:    `button[aria-label="完全访问"]`,
					PermissionFull:      `^完全访问$`,
				},
			},
			Input: InputProfile{Strategy: "auto", ClickX: 0.5, ClickY: 0.88},
			// The daily check-in banner (立即签到/签到) is delivered once per day
			// several minutes after the first launch; the reliable path is the
			// account menu: avatar button → 每日签到 → banner 签到 button.
			Checkin: CheckinProfile{
				Pattern:          `^(立即签到|签到|领取|立即领取|打卡)$`,
				Entrance:         `^每日签到$`,
				EntranceSelector: `button[class*="accountTrigger"]`,
				HoldSeconds:      6,
				ClickWaitSeconds: 60,
			},
		},
		{
			Name:         "dumate",
			Kind:         "cdp",
			ProcessNames: []string{"DuMate", "dumate"},
			WindowTitle:  `(?i)(du\s*mate|百度搭子)`,
			Launch: []string{
				`%LOCALAPPDATA%\Programs\DuMate\DuMate.exe`,
				`%PROGRAMFILES%\DuMate\DuMate.exe`,
				`/Applications/DuMate.app/Contents/MacOS/DuMate`,
				`$HOME/Applications/DuMate.app/Contents/MacOS/DuMate`,
			},
			LaunchArgs: []string{"--remote-debugging-port=9225"},
			CDP: CDPProfile{
				RestartIfRunning: true,
				Port:             9225,
				Composer:         `[contenteditable="true"]`,
				SendButton:       `button[title="发送"]`,
				Assistant:        `[class*="messageWrapper-"] [class*="markdownBody-"]`,
				ReplaceDraft:     true,
				Setup: &SetupProfile{
					NewTaskText:          `^新任务$`,
					WorkspaceButton:      `button[class*="trigger-hfjjZ4"]`,
					WorkspaceButtonText:  `^工作区文件夹`,
					WorkspaceOption:      `^选择本地文件夹$`,
					PermissionButton:     `button[class*="trigger-Cp7Hjm"]`,
					PermissionButtonText: `^(完全访问|默认权限)$`,
					PermissionFull:       `^完全访问$`,
				},
			},
			Input: InputProfile{Strategy: "auto", ClickX: 0.5, ClickY: 0.88},
		},
		{
			Name:         "minimax",
			Kind:         "cdp",
			ProcessNames: []string{"MiniMax Code", "MiniMax", "minimax"},
			WindowTitle:  `(?i)minimax`,
			Launch: []string{
				`%LOCALAPPDATA%\Programs\MiniMax Code\MiniMax Code.exe`,
				`%PROGRAMFILES%\MiniMax Code\MiniMax Code.exe`,
				`/Applications/MiniMax Code.app/Contents/MacOS/MiniMax Code`,
				`$HOME/Applications/MiniMax Code.app/Contents/MacOS/MiniMax Code`,
			},
			LaunchArgs: []string{"--remote-debugging-port=9226"},
			CDP: CDPProfile{
				RestartIfRunning: true,
				Port:             9226,
				Composer:         `[contenteditable="true"]`,
				SendButton:       "",
				Assistant:        `[class*="mavis-answer-flow"]`,
				ReplaceDraft:     true,
				SubmitKey:        "Enter",
				Setup: &SetupProfile{
					NewTaskText:          `^新建任务`,
					WorkspaceButton:      `button[class*="max-w-[220px]"]`,
					WorkspaceButtonText:  `^选择文件夹$`,
					WorkspaceOption:      `^新建项目$`,
					WorkspaceInput:       `input[placeholder="项目名称"]`,
					WorkspacePickButton:  `^添加$`,
					WorkspaceConfirm:     `^创建项目$`,
					WorkspaceTrust:       `^信任文件夹$`,
					PermissionButtonText: `^(智能授权|始终授权|主动询问)$`,
					PermissionFull:       `^始终授权$`,
				},
			},
			Input: InputProfile{Strategy: "auto", ClickX: 0.5, ClickY: 0.88},
			// The usage-ring button opens a popover whose check-in section
			// claims via 签到得 N; without opening it nothing is clickable.
			Checkin: CheckinProfile{
				Pattern:          `^(签到得\s*\d+|立即签到|签到|领取|立即领取|打卡)$`,
				EntranceSelector: `button[data-testid="sidebar-usage-ring"]`,
				HoldSeconds:      6,
				ClickWaitSeconds: 30,
			},
		},
		{
			// 豆包工作: Chromium shell whose page target answers only part of
			// the DevTools protocol, so it is driven through UI Automation.
			Name:         "doubao",
			Kind:         "gui",
			ProcessNames: []string{"DoubaoWork", "DoubaoWork.exe"},
			WindowTitle:  `(?i)(豆包|doubao)`,
			Launch: []string{
				`%LOCALAPPDATA%\DoubaoWork\Application\DoubaoWork.exe`,
				`%LOCALAPPDATA%\DoubaoWork\Application\app\DoubaoWork.exe`,
				`/Applications/DoubaoWork.app/Contents/MacOS/DoubaoWork`,
				`$HOME/Applications/DoubaoWork.app/Contents/MacOS/DoubaoWork`,
			},
			// 豆包工作的输入区是自绘的，UIA 里没有 Edit 控件，只能按坐标点击后粘贴。
			Input: InputProfile{Strategy: "auto", ClickX: 0.62, ClickY: 0.88},
		},
	}
}

// ExpandPath expands %VAR% (Windows habit) and $VAR/${VAR} in a configured
// executable path.
func ExpandPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = winEnvRe.ReplaceAllStringFunc(raw, func(m string) string {
		name := strings.Trim(m, "%")
		if v := os.Getenv(name); v != "" {
			return v
		}
		return m
	})
	return os.ExpandEnv(raw)
}

var winEnvRe = regexp.MustCompile(`%[^%]+%`)

// firstLaunchPath returns the first configured executable that exists.
func firstLaunchPath(p Profile) string {
	for _, raw := range p.Launch {
		path := ExpandPath(raw)
		if path == "" {
			continue
		}
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return path
		}
	}
	return ""
}

// LoadProfilesFile reads {"backends": {name: Profile, …}} or a bare map.
func LoadProfilesFile(path string) ([]Profile, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read backends config: %w", err)
	}
	var doc struct {
		Backends map[string]Profile `json:"backends"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse backends config %s: %w", path, err)
	}
	out := make([]Profile, 0, len(doc.Backends))
	for name, p := range doc.Backends {
		if strings.TrimSpace(p.Name) == "" {
			p.Name = name
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// MergeProfiles overlays overrides on base by name. Nested structs are
// replaced wholesale when the override supplies them, which keeps the merge
// predictable for hand-written JSON.
func MergeProfiles(base, overrides []Profile) []Profile {
	out := make([]Profile, 0, len(base)+len(overrides))
	index := map[string]int{}
	for _, p := range base {
		p = p.Normalize()
		index[p.Name] = len(out)
		out = append(out, p)
	}
	for _, p := range overrides {
		p = p.Normalize()
		if i, ok := index[p.Name]; ok {
			out[i] = mergeProfile(out[i], p)
			continue
		}
		index[p.Name] = len(out)
		out = append(out, p)
	}
	return out
}

func mergeProfile(base, over Profile) Profile {
	merged := base
	if over.Kind != "" {
		merged.Kind = over.Kind
	}
	if len(over.ProcessNames) > 0 {
		merged.ProcessNames = over.ProcessNames
	}
	if over.WindowTitle != "" {
		merged.WindowTitle = over.WindowTitle
	}
	if len(over.Launch) > 0 {
		merged.Launch = over.Launch
	}
	if len(over.LaunchArgs) > 0 {
		merged.LaunchArgs = over.LaunchArgs
	}
	if over.CDP != (CDPProfile{}) {
		merged.CDP = over.CDP
	}
	merged.AlwaysHandoff = over.AlwaysHandoff
	if len(over.BusyPatterns) > 0 {
		merged.BusyPatterns = over.BusyPatterns
	}
	if over.Input != (InputProfile{}) {
		merged.Input = over.Input
	}
	if over.Output != (OutputProfile{}) {
		merged.Output = over.Output
	}
	if over.Timing != (TimingProfile{}) {
		merged.Timing = over.Timing
	}
	if len(over.Quota.Patterns) > 0 {
		merged.Quota = over.Quota
	}
	if strings.TrimSpace(over.Checkin.Pattern) != "" || over.Checkin.HoldSeconds > 0 || over.Checkin.ClickWaitSeconds > 0 || strings.TrimSpace(over.Checkin.Entrance) != "" || strings.TrimSpace(over.Checkin.EntranceSelector) != "" {
		if strings.TrimSpace(over.Checkin.Pattern) == "" {
			over.Checkin.Pattern = merged.Checkin.Pattern
		}
		merged.Checkin = over.Checkin
	}
	return merged.Normalize()
}
