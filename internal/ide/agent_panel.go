package ide

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/liostech/lioside/internal/acp"
	"github.com/liostech/lioside/internal/lioslab"
)

// renderAgentPanel renders the Zed-style Right Dock AI Assistant (ACP v1 + LiteLLM Gateway).
func (a *App) renderAgentPanel(c *ui.Context) {
	ui.Column(c).
		Fill().
		MinWidth(0).
		MinHeight(0).
		Background(Colors.Dock).
		BorderWidth(0, 0, 0, 1).
		BorderColor(Colors.Border).
		Children(func() {
			a.renderAgentHeader(c)
			if strings.TrimSpace(a.ProjectDir) == "" {
				a.renderAgentNoProjectGate(c)
				return
			}
			a.renderAgentStatusStrip(c)
			a.renderAgentTimeline(c)
			if a.Agent.PendingPerm != nil {
				a.renderAgentPermissionCard(c, a.Agent.PendingPerm)
			}
			a.renderAgentComposer(c)
		})
}

func (a *App) renderAgentHeader(c *ui.Context) {
	ui.Row(c).
		FillWidth().
		Height(30).
		Padding(0, 8).
		Gap(5).
		AlignItems(ui.Center).
		Background(Colors.TabBar).
		BorderWidth(0, 0, 1, 0).
		BorderColor(Colors.Border).
		Shrink(0).
		Children(func() {
			ui.Icon(c, icSparkles).FontSize(13).TextColor(Colors.Accent)

			// Provider dropdown (Lios AI Gateway / Antigravity / Claude Code / Codex / Custom ACP)
			providerNames := make([]string, 0, len(a.Agent.Providers))
			nameToID := make(map[string]string, len(a.Agent.Providers))
			activeName := ""
			for _, p := range a.Agent.Providers {
				providerNames = append(providerNames, p.Name)
				nameToID[p.Name] = p.ID
				if p.ID == a.Agent.ActiveID {
					activeName = p.Name
				}
			}
			if activeName == "" && len(providerNames) > 0 {
				activeName = providerNames[0]
			}
			selName := activeName
			if zedSelect(c, &selName, providerNames, nil, "Select AI Provider (ACP Agent or LiteLLM Gateway)").Changed() {
				if id, ok := nameToID[selName]; ok {
					a.SelectAgentProvider(id)
				}
			}

			ui.Box(c).Grow(1)

			// YOLO Mode toggle (auto-approves all ACP edits, MCP tools, and shell commands)
			yoloTip := "YOLO Mode (OFF): click to auto-approve all AI file edits, tools & commands"
			if a.Prefs.AgentYoloMode {
				yoloTip = "YOLO Mode (ON): auto-approving all AI file edits, tools & commands"
			}
			yoloBtn := ui.ButtonBase(c).
				Height(20).Padding(0, 6).Radius(4).
				AlignItems(ui.Center).Justify(ui.Center).
				Cursor(ui.CursorPointer).
				Tooltip(yoloTip)
			if a.Prefs.AgentYoloMode {
				yoloBtn.Background(Colors.WarningBg).Border(1, Colors.Warning)
			} else if yoloBtn.Hovered() {
				yoloBtn.Background(Colors.SurfaceHov).Border(1, Colors.Border)
			} else {
				yoloBtn.Border(1, Colors.BorderSub)
			}
			yoloBtn.Children(func() {
				fg := Colors.TextDim
				if a.Prefs.AgentYoloMode {
					fg = Colors.Warning
				}
				ui.Text(c, "YOLO").FontSize(9.5).FontWeight(700).TextColor(fg).NoWrap()
			})
			if yoloBtn.Clicked() {
				a.ToggleAgentYoloMode()
			}

			if zedIconBtn(c, icPlus, "New AI Conversation Thread", false).Clicked() {
				a.NewAgentThread()
			}
			if zedIconBtn(c, icFileConfig, "Configure AI Providers, LiteLLM Gateway & ACP CLI", a.Agent.SettingsOpen).Clicked() {
				a.RefreshAgentProviders()
				a.Agent.SettingsOpen = true
			}
			if zedIconBtn(c, icClose, a.TipWithShortcut("Close AI Agent Panel", "view.agent"), false).Clicked() {
				a.ToggleAgentPanel()
			}
		})
}

func (a *App) renderAgentStatusStrip(c *ui.Context) {
	prof := acp.FindProvider(a.Agent.Providers, a.Agent.ActiveID)
	dotCol := Colors.TextDim
	if a.Agent.Streaming || a.Agent.Connecting {
		dotCol = Colors.Accent
	} else if a.Agent.Connected {
		dotCol = Colors.Success
	} else if !prof.Available {
		dotCol = Colors.Warning
	}

	ui.Row(c).
		FillWidth().
		Height(26).
		Padding(0, 8).
		Gap(6).
		AlignItems(ui.Center).
		Background(Colors.Dock).
		BorderWidth(0, 0, 1, 0).
		BorderColor(Colors.BorderSub).
		Shrink(0).
		Children(func() {
			if a.Agent.Streaming || a.Agent.Connecting {
				ui.Spinner(c).FontSize(10).TextColor(Colors.Accent).Label("Agent active")
			} else {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(dotCol)
			}
			status := a.Agent.StatusText
			if status == "" || status == "Disconnected" {
				status = prof.StatusNote
			}
			// When live config dropdowns (Model / Thinking / Mode) are loaded, keep status ultra-compact so selectors fit cleanly!
			if len(a.Agent.ConfigOptions) > 0 || prof.Kind == acp.ProviderLiteLLM {
				stLbl := "Ready"
				if a.Agent.Connecting {
					stLbl = "Connecting…"
				} else if a.Agent.Streaming {
					stLbl = "Working…"
				} else if !a.Agent.Connected {
					stLbl = status
				}
				ui.Box(c).MaxWidth(110).MinWidth(0).Clip().Shrink(0).Children(func() {
					ui.Text(c, stLbl).FontSize(10.5).TextColor(Colors.TextDim).NoWrap().Ellipsis("…")
				})
				ui.ScrollHorizontal(c).Grow(1).MinWidth(0).FillHeight().Scrollbars(false).Children(func() {
					ui.Row(c).FillHeight().Gap(5).AlignItems(ui.Center).Children(func() {
						a.renderAgentConfigStrip(c, prof)
					})
				})
			} else {
				ui.Box(c).Grow(1).MinWidth(0).Clip().Children(func() {
					ui.Text(c, status).FontSize(11).TextColor(Colors.TextMuted).NoWrap().Ellipsis("…")
				})
				if !a.Agent.Connecting && !a.Agent.Connected && prof.Available {
					if zedGhostBtn(c, icPlug, "Connect", false).Tooltip("Connect to ACP Agent now to load Model & Mode options").Clicked() {
						a.ConnectAgentAsync()
					}
				}
				a.renderAgentConfigStrip(c, prof)
			}
		})
}

func (a *App) renderAgentConfigStrip(c *ui.Context, prof acp.ProviderProfile) {
	// 1. Live ACP v1 configOptions (model, thought_level, mode, speed) returned by agent
	if len(a.Agent.ConfigOptions) > 0 {
		for _, opt := range a.Agent.ConfigOptions {
			if len(opt.Choices) == 0 {
				continue
			}
			o := opt
			labels := make([]string, 0, len(o.Choices))
			labelToVal := make(map[string]string, len(o.Choices))
			curLabel := o.CurrentValue
			for _, ch := range o.Choices {
				lbl := ch.Name
				if lbl == "" {
					lbl = ch.Value
				}
				labels = append(labels, lbl)
				labelToVal[lbl] = ch.Value
				if ch.Value == o.CurrentValue {
					curLabel = lbl
				}
			}
			tip := o.Name
			if o.Description != "" {
				tip += " — " + o.Description
			}
			if zedSelect(c, &curLabel, labels, nil, tip).Changed() {
				if val, ok := labelToVal[curLabel]; ok {
					a.SetAgentConfigOption(o.ID, val)
				}
			}
		}
		return
	}

	// 2. Built-in Lioslab AI (uses shared lioslab.dev account & credit wallet)
	if prof.ID == "lioslab" {
		modelOpts := []string{"lioslab-fast", "lioslab-pro"}
		curModel := a.Prefs.LioslabAIModel
		if curModel != "lioslab-pro" {
			curModel = "lioslab-fast"
		}
		if zedSelect(c, &curModel, modelOpts, nil, "Select Lioslab AI Tier (Fast uses free trial & top-up credits; Pro uses paid/Pro balance)").Changed() {
			a.Prefs.LioslabAIModel = curModel
			a.SaveAppState()
			a.RefreshAgentProviders()
			if a.Agent.Session != nil {
				a.DisconnectAgent()
				a.ConnectAgentAsync()
			}
		}
		if a.Cloud != nil && a.Cloud.Authenticated {
			balLbl := lioslab.FormatCreditsIDR(a.Cloud.Credits.Total)
			if compactBtn(c, balLbl, false).Tooltip("Shared Lioslab AI Credit Balance — click to view account or Top Up").Clicked() {
				a.Cloud.AccountModalOpen = true
				a.RefreshLioslabAccountAsync()
			}
		} else if a.Cloud != nil {
			if accentPill(c, "Sign in with Lioslab", Colors.AccentBg, Colors.Accent, false).Padding(0, 8).Clicked() {
				a.Cloud.AccountModalOpen = true
			}
		}
		return
	}

	// 3. Pre-connect controls for custom LiteLLM Gateway (Model + Thinking Level right in the strip!)
	if prof.Kind == acp.ProviderLiteLLM {
		modelOpts := append([]string(nil), a.Agent.GatewayModels...)
		if a.Prefs.GatewayModel != "" && !strings.Contains("\n"+strings.Join(modelOpts, "\n")+"\n", "\n"+a.Prefs.GatewayModel+"\n") {
			modelOpts = append([]string{a.Prefs.GatewayModel}, modelOpts...)
		}
		if len(modelOpts) <= 1 {
			for _, preset := range []string{"claude-sonnet-4", "gpt-5", "gemini-2.5-pro", "deepseek-r1"} {
				if preset != a.Prefs.GatewayModel {
					modelOpts = append(modelOpts, preset)
				}
			}
		}
		curModel := a.Prefs.GatewayModel
		if curModel == "" && len(modelOpts) > 0 {
			curModel = modelOpts[0]
		}
		if zedSelect(c, &curModel, modelOpts, nil, "Select Gateway Model (or Fetch Models in Settings)").Changed() {
			a.Prefs.GatewayModel = curModel
			a.SaveAppState()
		}

		thoughtOpts := []string{"off", "low", "medium", "high"}
		curThought := a.Prefs.GatewayThinkingLevel
		if curThought == "" {
			curThought = "medium"
		}
		if zedSelect(c, &curThought, thoughtOpts, icSparkles, "Thinking / Reasoning Effort Level").Changed() {
			a.Prefs.GatewayThinkingLevel = curThought
			a.SaveAppState()
		}
		return
	}

	// 3. Fallback ACP mode selector when agent advertises modes without configOptions
	if a.Agent.Session != nil && len(a.Agent.Session.Modes()) > 0 {
		modes := a.Agent.Session.Modes()
		cur := a.Agent.Session.CurrentMode()
		modeNames := make([]string, 0, len(modes))
		for _, m := range modes {
			modeNames = append(modeNames, m.ID)
		}
		if zedSelect(c, &cur, modeNames, nil, "Switch ACP Agent Mode").Changed() {
			go func(m string) {
				_ = a.Agent.Session.SetMode(context.Background(), m)
			}(cur)
		}
	}
}

func (a *App) renderAgentTimeline(c *ui.Context) {
	ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Padding(10).Children(func() {
		if len(a.Agent.Messages) == 0 {
			a.renderAgentEmptyState(c)
			return
		}
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for _, msg := range a.Agent.Messages {
				a.renderAgentMessage(c, msg)
			}
		})
	})
}

func (a *App) renderAgentNoProjectGate(c *ui.Context) {
	ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Padding(20, 14).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Column(c).FillWidth().Padding(14).Gap(8).Radius(7).
				Background(Colors.Surface).Border(1, Colors.Border).
				Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icFolder).FontSize(16).TextColor(Colors.Accent)
						ui.Text(c, "Open or Create a Project First").FontSize(13).FontWeight(600).TextColor(Colors.Text)
					})
					ui.Text(c, "AI Assistant (ACP & Lioslab AI) runs inside an active embedded project folder so generated firmware (src/main.cpp), platformio.ini, 2D wiring (lioslab.json), and 3D scenes (scene.tsx) are saved directly to your workspace.").
						FontSize(11.5).TextColor(Colors.TextMuted)
					ui.Row(c).FillWidth().Gap(8).PaddingTop(4).Children(func() {
						if accentPill(c, "New Embedded Project", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 12).Clicked() {
							a.NewProjOpen = true
						}
						if zedGhostBtn(c, icFolder, "Open Folder…", false).Clicked() {
							a.OpenFolderDialog()
						}
					})
				})

			if len(a.Prefs.RecentProjects) > 0 {
				ui.Text(c, "RECENT PROJECTS").FontSize(10).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(4)
				shown := 0
				for _, rp := range a.Prefs.RecentProjects {
					if shown >= 4 {
						break
					}
					if st, err := os.Stat(rp); err != nil || !st.IsDir() {
						continue
					}
					projPath := rp
					shown++
					btn := ui.ButtonBase(c).
						Key("recent-agent-"+projPath).
						FillWidth().Padding(7, 10).Radius(5).
						Background(Colors.Surface).Border(1, Colors.BorderSub).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if btn.Hovered() {
						btn.Background(Colors.SurfaceHov).Border(1, Colors.Border)
					}
					btn.Children(func() {
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							ui.Text(c, filepath.Base(projPath)).FontSize(11.5).FontWeight(600).TextColor(Colors.Text).NoWrap().Ellipsis("…")
							ui.Text(c, projPath).Font("monospace").FontSize(10).TextColor(Colors.TextDim).NoWrap().Ellipsis("…")
						})
					})
					if btn.Clicked() {
						a.OpenProject(projPath)
					}
				}
			}
		})
	})
}

func (a *App) renderAgentEmptyState(c *ui.Context) {
	prof := acp.FindProvider(a.Agent.Providers, a.Agent.ActiveID)
	ui.Column(c).FillWidth().Padding(18, 12).Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icSparkles).FontSize(18).TextColor(Colors.Accent)
			ui.Text(c, "Embedded AI Assistant").FontSize(14).FontWeight(600).TextColor(Colors.Text)
		})
		ui.Text(c, "Chat via ACP (Antigravity, Claude Code, Codex) or your own LiteLLM / OpenAI-compatible gateway. Attach active code, compiler errors, platformio.ini, or serial logs with one click.").
			FontSize(11.5).TextColor(Colors.TextMuted)

		// Active provider card
		ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(6).Background(Colors.Surface).Border(1, Colors.Border).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, prof.Name).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
				if zedGhostBtn(c, icFileConfig, "Configure", false).Tooltip("Open AI Provider & LiteLLM Settings").Clicked() {
					a.Agent.SettingsOpen = true
				}
			})
			ui.Text(c, prof.Description).FontSize(11).TextColor(Colors.TextMuted)
			ui.Text(c, prof.StatusNote).Font("monospace").FontSize(10.5).TextColor(Colors.Accent)
		})

		// Quick starter prompts for embedded dev
		ui.Text(c, "QUICK PROMPTS").FontSize(10).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(4)
		starters := []struct {
			label  string
			prompt string
		}{
			{"Fix current build errors", "Inspect my current diagnostics and platformio.ini, then fix the firmware build errors."},
			{"Explain active firmware file", "Explain what the active file does, including pin assignments and timing."},
			{"Add unit test for active env", "Write a PlatformIO Unity test under test/ for this project's main logic."},
		}
		for _, st := range starters {
			btn := ui.ButtonBase(c).
				FillWidth().Padding(7, 10).Radius(5).
				Background(Colors.Surface).Border(1, Colors.BorderSub).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if btn.Hovered() {
				btn.Background(Colors.SurfaceHov).Border(1, Colors.Border)
			}
			btn.Children(func() {
				ui.Text(c, st.label).FontSize(11.5).TextColor(Colors.Text)
			})
			if btn.Clicked() {
				a.Agent.Input = st.prompt
				if st.label == "Fix current build errors" {
					a.Agent.AttachProblems = true
					a.Agent.AttachINI = true
				}
				a.SendAgentPrompt()
			}
		}
	})
}

func (a *App) renderAgentMessage(c *ui.Context, msg *AgentMessage) {
	switch msg.Role {
	case "user":
		ui.Column(c).
			FillWidth().
			Padding(8, 10).
			Gap(5).
			Radius(6).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "You").FontSize(10.5).FontWeight(600).TextColor(Colors.Accent)
					for _, chip := range msg.ContextChips {
						ui.Box(c).Padding(1, 5).Radius(3).Background(Colors.Dock).Children(func() {
							ui.Text(c, chip).Font("monospace").FontSize(9.5).TextColor(Colors.TextMuted)
						})
					}
				})
				ui.Text(c, msg.Text).FontSize(12).TextColor(Colors.Text)
			})

	case "error":
		ui.Column(c).
			FillWidth().
			Padding(8, 10).
			Gap(4).
			Radius(6).
			Background(Colors.DangerBg).
			Border(1, ui.RGBA(224, 108, 117, 0.45)).
			Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icErrorCircle).FontSize(12).TextColor(Colors.Danger)
					ui.Text(c, "Agent Error").FontSize(11).FontWeight(600).TextColor(Colors.Danger)
				})
				ui.Text(c, msg.Text).Font("monospace").FontSize(11).TextColor(Colors.Text)
			})

	default:
		ui.Column(c).FillWidth().Gap(6).Padding(2, 2).Children(func() {
			// Collapsible Thinking block
			if msg.Thought != "" {
				thBtn := ui.ButtonBase(c).
					FillWidth().MinWidth(0).Padding(4, 8).Gap(5).Radius(4).
					Background(Colors.Surface).AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).Clip()
				thBtn.Children(func() {
					chev := icChevronRight
					if msg.ShowThought {
						chev = icChevronDown
					}
					ui.Icon(c, chev).FontSize(10).TextColor(Colors.TextMuted).Shrink(0)
					ui.Text(c, "Thinking").FontSize(11).FontWeight(500).TextColor(Colors.TextMuted).NoWrap()
				})
				if thBtn.Clicked() {
					msg.ShowThought = !msg.ShowThought
				}
				if msg.ShowThought {
					ui.Box(c).FillWidth().MinWidth(0).Padding(6, 8).Radius(4).Background(Colors.EditorBg).Border(1, Colors.BorderSub).Clip().Children(func() {
						ui.Text(c, msg.Thought).Font("monospace").FontSize(10.5).TextColor(Colors.TextDim)
					})
				}
			}

			// Plan checklist
			if len(msg.Plan) > 0 {
				ui.Column(c).FillWidth().Padding(7, 9).Gap(3).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
					ui.Text(c, "PLAN").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim)
					for _, step := range msg.Plan {
						col := Colors.TextMuted
						prefix := "○ "
						switch step.Status {
						case "completed":
							col = Colors.Success
							prefix = "✓ "
						case "in_progress":
							col = Colors.Accent
							prefix = "▸ "
						}
						ui.Text(c, prefix+step.Content).FontSize(11).TextColor(col)
					}
				})
			}

			// Tool Call rows (clipped cleanly so long paths never overflow the resizable panel)
			for _, tc := range msg.ToolCalls {
				tcCol := Colors.Accent
				tcIcon := icTerminal
				switch tc.Status {
				case "completed":
					tcCol = Colors.Success
					tcIcon = icCheck
				case "failed":
					tcCol = Colors.Danger
					tcIcon = icErrorCircle
				}
				row := ui.ButtonBase(c).
					FillWidth().MinWidth(0).Padding(5, 8).Gap(6).Radius(4).
					Background(Colors.Surface).Border(1, Colors.BorderSub).
					AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).Clip()
				if row.Hovered() {
					row.Background(Colors.SurfaceHov)
				}
				row.Children(func() {
					if tc.Status == "in_progress" || tc.Status == "pending" {
						ui.Spinner(c).FontSize(10).TextColor(Colors.Accent).Label(tc.Title)
					} else {
						ui.Icon(c, tcIcon).FontSize(11).TextColor(tcCol).Shrink(0)
					}
					title := compactToolTitle(tc.Title, tc.Kind)
					ui.Box(c).Grow(1).MinWidth(0).Clip().Children(func() {
						ui.Text(c, title).Font("monospace").FontSize(10.5).TextColor(Colors.Text).NoWrap().Ellipsis("…")
					})
					if tc.Status != "" {
						statusLbl := tc.Status
						if statusLbl == "in_progress" {
							statusLbl = "running"
						}
						ui.Text(c, statusLbl).FontSize(10).TextColor(tcCol).NoWrap().Shrink(0)
					}
				})
				if row.Clicked() {
					tc.Expanded = !tc.Expanded
				}
				if tc.Expanded && (tc.Input != "" || tc.Output != "") {
					ui.Column(c).FillWidth().MinWidth(0).Padding(6, 8).Gap(4).Radius(4).Background(Colors.EditorBg).Border(1, Colors.BorderSub).Clip().Children(func() {
						if tc.Input != "" {
							ui.Text(c, "In: "+tc.Input).Font("monospace").FontSize(10).TextColor(Colors.TextDim)
						}
						if tc.Output != "" {
							out := tc.Output
							if len(out) > 600 {
								out = out[:600] + "\n…"
							}
							ui.Text(c, out).Font("monospace").FontSize(10).TextColor(Colors.TextMuted)
						}
					})
				}
			}

			// Assistant main response body (native MyGo streaming Markdown renderer with clickable file links & Copy/Insert code blocks)
			if msg.Text != "" {
				isStreaming := a.Agent.Streaming && msg == a.currentAgentReply()
				a.renderAgentMarkdown(c, msg.Text, isStreaming)
			} else if a.Agent.Streaming && msg == a.currentAgentReply() {
				ui.Row(c).Gap(6).Padding(4).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Waiting for agent")
					ui.Text(c, "Waiting for response…").FontSize(11.5).TextColor(Colors.TextMuted)
				})
			}
		})
	}
}

func (a *App) renderAgentPermissionCard(c *ui.Context, req *acp.PermissionRequest) {
	ui.Column(c).
		FillWidth().
		Padding(9, 10).
		Gap(6).
		Background(Colors.WarningBg).
		BorderWidth(1, 0, 0, 0).
		BorderColor(Colors.Warning).
		Shrink(0).
		Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icWarnTri).FontSize(13).TextColor(Colors.Warning)
				ui.Text(c, "Permission Required").FontSize(11.5).FontWeight(600).TextColor(Colors.Warning)
			})
			ui.Text(c, req.Title).Font("monospace").FontSize(11.5).TextColor(Colors.Text)
			if req.Detail != "" {
				ui.Text(c, req.Detail).Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted)
			}
			ui.Row(c).FillWidth().Gap(6).PaddingTop(2).Children(func() {
				for _, opt := range req.Options {
					bg := Colors.Surface
					fg := Colors.Text
					if opt.Kind == "allow_once" || opt.Kind == "allow_always" {
						bg = Colors.AccentBg
						fg = Colors.Accent
					} else if strings.HasPrefix(opt.Kind, "reject") {
						bg = Colors.DangerBg
						fg = Colors.Danger
					}
					btn := ui.ButtonBase(c).
						Height(24).Padding(0, 9).Radius(4).
						Background(bg).Border(1, Colors.Border).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					btn.Children(func() {
						ui.Text(c, opt.Name).FontSize(11).FontWeight(500).TextColor(fg).NoWrap()
					})
					if btn.Clicked() && req.Respond != nil {
						cancelled := strings.HasPrefix(opt.Kind, "reject")
						req.Respond(opt.OptionID, cancelled)
					}
				}
			})
		})
}

func (a *App) renderAgentComposer(c *ui.Context) {
	ui.Column(c).
		FillWidth().
		Padding(8).
		Gap(6).
		Background(Colors.Chrome).
		BorderWidth(1, 0, 0, 0).
		BorderColor(Colors.Border).
		Shrink(0).
		Children(func() {
			// Embedded context attachment pills
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				ctxToggle := func(label string, tip string, active *bool) {
					bg := Colors.Surface
					fg := Colors.TextMuted
					border := Colors.BorderSub
					if *active {
						bg = Colors.AccentBg
						fg = Colors.Accent
						border = ui.RGBA(97, 175, 239, 0.45)
					}
					b := ui.ButtonBase(c).
						Height(20).Padding(0, 6).Radius(4).
						Background(bg).Border(1, border).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Tooltip(tip)
					b.Children(func() {
						ui.Text(c, label).FontSize(10).FontWeight(500).TextColor(fg).NoWrap()
					})
					if b.Clicked() {
						*active = !*active
					}
				}
				ctxToggle("+ File", "Attach active editor file", &a.Agent.AttachFile)
				ctxToggle("+ Problems", "Attach current compiler & clangd diagnostics", &a.Agent.AttachProblems)
				ctxToggle("+ pio.ini", "Attach platformio.ini", &a.Agent.AttachINI)
				ctxToggle("+ Serial", "Attach recent Serial Monitor output", &a.Agent.AttachSerial)
				ctxToggle("+ Sim", "Attach live Lioslab 2D simulator board, parts, wiring & pin states", &a.Agent.AttachSim)
			})

			// Prompt textarea
			ta := ui.TextArea(c, &a.Agent.Input).
				Placeholder("Ask AI about your firmware, pins, errors… (Cmd+Enter to send)").
				FillWidth().
				Height(68)
			if ta.Submitted() {
				a.SendAgentPrompt()
			}

			// Footer actions
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Cmd+Enter to send").FontSize(10).TextColor(Colors.TextDim).Grow(1)
				if a.Agent.Streaming {
					stopBtn := ui.ButtonBase(c).
						Height(24).Padding(0, 10).Gap(5).Radius(4).
						Background(Colors.DangerBg).Border(1, Colors.Danger).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					stopBtn.Children(func() {
						ui.Icon(c, icStop).FontSize(10).TextColor(Colors.Danger)
						ui.Text(c, "Stop").FontSize(11).FontWeight(500).TextColor(Colors.Danger)
					})
					if stopBtn.Clicked() {
						a.CancelAgentTurn()
					}
				} else {
					sendBtn := ui.ButtonBase(c).
						Height(24).Padding(0, 10).Gap(5).Radius(4).
						Background(Colors.Accent).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					sendBtn.Children(func() {
						ui.Icon(c, icSend).FontSize(11).TextColor(Colors.EditorBg)
						ui.Text(c, "Send").FontSize(11).FontWeight(600).TextColor(Colors.EditorBg)
					})
					if sendBtn.Clicked() {
						a.SendAgentPrompt()
					}
				}
			})
		})
}

// renderAgentSettingsDialog configures LiteLLM / OpenAI-compatible Gateway & ACP CLI agents.
func (a *App) renderAgentSettingsDialog(c *ui.Context) {
	if !a.Agent.SettingsOpen {
		return
	}
	ui.DialogBase(c, &a.Agent.SettingsOpen, func(backdrop ui.Element, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(540).
			MaxHeight(640).
			Background(Colors.Dock).
			Border(1, Colors.Border).
			Radius(8).
			Padding(16).
			Gap(12).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, icSparkles).FontSize(15).TextColor(Colors.Accent)
					ui.Text(c, "AI Assistant Settings (ACP & LiteLLM Gateway)").FontSize(14).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Agent.SettingsOpen = false
					}
				})

				ui.Scroll(c).FillWidth().MaxHeight(490).Children(func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						// Section 1: Own LiteLLM / OpenRouter-style Gateway
						ui.Column(c).FillWidth().Padding(10).Gap(8).Radius(6).Background(Colors.Surface).Border(1, Colors.Border).Children(func() {
							ui.Text(c, "Lios AI Gateway (LiteLLM / OpenAI-Compatible)").FontSize(12).FontWeight(600).TextColor(Colors.Text)
							ui.Text(c, "Point to your own LiteLLM Proxy or OpenRouter-compatible endpoint. Built-in tool calling & workspace permissions work out of the box.").FontSize(11).TextColor(Colors.TextMuted)

							ui.Column(c).FillWidth().Gap(3).Children(func() {
								ui.Text(c, "Base URL").FontSize(11).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Prefs.GatewayBaseURL).Placeholder("https://api.yourdomain.com/v1").FillWidth()
							})
							ui.Column(c).FillWidth().Gap(3).Children(func() {
								ui.Text(c, "API Key").FontSize(11).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Prefs.GatewayAPIKey).Placeholder("sk-...").FillWidth()
							})
							ui.Column(c).FillWidth().Gap(3).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
									ui.Text(c, "Model ID").FontSize(11).TextColor(Colors.TextMuted).Grow(1)
									label := "Fetch Models"
									if a.Agent.FetchingModels {
										label = "Fetching…"
									}
									if zedGhostBtn(c, icRefresh, label, false).Tooltip("Query GET /v1/models from Gateway").Clicked() {
										a.FetchGatewayModelsAsync()
									}
								})
								ui.TextInput(c, &a.Prefs.GatewayModel).Placeholder("claude-sonnet-4").FillWidth()
								if len(a.Agent.GatewayModels) > 0 {
									ui.Row(c).FillWidth().Gap(4).Wrap().PaddingTop(2).Children(func() {
										limit := min(len(a.Agent.GatewayModels), 8)
										for i := 0; i < limit; i++ {
											m := a.Agent.GatewayModels[i]
											if zedGhostBtn(c, nil, m, a.Prefs.GatewayModel == m).Clicked() {
												a.Prefs.GatewayModel = m
											}
										}
									})
								}
							})
							ui.Column(c).FillWidth().Gap(3).Children(func() {
								ui.Text(c, "Top-Up / Billing URL (optional, for future credit top-up)").FontSize(11).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Prefs.GatewayTopUpURL).Placeholder("https://billing.yourdomain.com/topup").FillWidth()
							})
						})

						// Section 2: Detected ACP CLI Agents
						ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(6).Background(Colors.Surface).Border(1, Colors.Border).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, "ACP v1 Local Agents (Antigravity, Claude Code, Codex)").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
								if zedGhostBtn(c, icRefresh, "Rescan PATH", false).Clicked() {
									a.RefreshAgentProviders()
								}
							})
							for _, p := range a.Agent.Providers {
								if p.Kind != acp.ProviderACPStdio {
									continue
								}
								ui.Row(c).FillWidth().Padding(4, 6).Gap(8).Radius(4).Background(Colors.Dock).AlignItems(ui.Center).Children(func() {
									dot := Colors.Warning
									if p.Available {
										dot = Colors.Success
									}
									ui.Box(c).Width(7).Height(7).Radius(4).Background(dot)
									ui.Column(c).Grow(1).MinWidth(0).Children(func() {
										ui.Text(c, p.Name).FontSize(11.5).FontWeight(500).TextColor(Colors.Text)
										ui.Text(c, p.StatusNote).Font("monospace").FontSize(10).TextColor(Colors.TextDim).NoWrap()
									})
								})
							}
						})

						// Section 3: Custom ACP Command
						ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(6).Background(Colors.Surface).Border(1, Colors.Border).Children(func() {
							ui.Text(c, "Custom ACP v1 Command").FontSize(12).FontWeight(600).TextColor(Colors.Text)
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								ui.Column(c).Grow(1).Gap(3).Children(func() {
									ui.Text(c, "Executable").FontSize(11).TextColor(Colors.TextMuted)
									ui.TextInput(c, &a.Prefs.CustomACPCommand).Placeholder("e.g. gemini, opencode, agy").FillWidth()
								})
								ui.Column(c).Grow(1).Gap(3).Children(func() {
									ui.Text(c, "Arguments").FontSize(11).TextColor(Colors.TextMuted)
									ui.TextInput(c, &a.Prefs.CustomACPArgs).Placeholder("e.g. --experimental-acp").FillWidth()
								})
							})
						})

						// Section 4: Permissions
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(Colors.Surface).Border(1, Colors.Border).AlignItems(ui.Center).Children(func() {
								ui.Column(c).Grow(1).Children(func() {
									ui.Text(c, "Auto-approve read-only workspace tools").FontSize(12).FontWeight(500).TextColor(Colors.Text)
									ui.Text(c, "File writes and terminal commands still prompt for approval.").FontSize(11).TextColor(Colors.TextMuted)
								})
								ui.Switch(c, &a.Prefs.AgentAutoApproveRead)
							})
							ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(Colors.Surface).Border(1, Colors.Border).AlignItems(ui.Center).Children(func() {
								ui.Column(c).Grow(1).Children(func() {
									ui.Text(c, "YOLO Mode (Auto-approve all actions)").FontSize(12).FontWeight(500).TextColor(Colors.Warning)
									ui.Text(c, "Automatically approves file edits, shell commands, and MCP tools, and requests YOLO mode from ACP agents.").FontSize(11).TextColor(Colors.TextMuted)
								})
								if ui.Switch(c, &a.Prefs.AgentYoloMode).Changed() {
									a.SetAgentYoloMode(a.Prefs.AgentYoloMode)
								}
							})
						})
					})
				})

				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
					saveBtn := ui.ButtonBase(c).
						Height(28).Padding(0, 14).Radius(5).
						Background(Colors.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					saveBtn.Children(func() {
						ui.Text(c, "Save & Apply").FontSize(12).FontWeight(600).TextColor(Colors.EditorBg)
					})
					if saveBtn.Clicked() {
						a.RefreshAgentProviders()
						a.DisconnectAgent()
						a.SaveAppState()
						a.Agent.SettingsOpen = false
						if a.ShowAgentPanel {
							a.ConnectAgentAsync()
						}
						a.queueToast("AI Settings Saved", fmt.Sprintf("Active provider: %s", acp.FindProvider(a.Agent.Providers, a.Agent.ActiveID).Name), false)
					}
				})
			})
	})
}

func (a *App) ensureAgentMarkdownOpts() *markdown.Options {
	if a.Agent.MarkdownOpts != nil {
		return a.Agent.MarkdownOpts
	}
	opts := &markdown.Options{
		Theme: &markdown.Theme{
			FontSize:            12,
			CodeFont:            a.MonoFont(),
			LineHeight:          1.48,
			CodeLineHeight:      1.4,
			Text:                Colors.Text,
			Muted:               Colors.TextMuted,
			Link:                Colors.Accent,
			Strong:              Colors.Text,
			StrongWeight:        600,
			Code:                ui.RGB(229, 192, 123),
			CodeBackground:      Colors.Surface,
			CodeSize:            0.9,
			InlineCodeSize:      0.92,
			BlockSpacing:        0.55,
			ItemSpacing:         0.22,
			QuoteBar:            Colors.Accent,
			QuoteText:           Colors.TextMuted,
			Rule:                Colors.Border,
			CodeBlockBackground: Colors.EditorBg,
			CodeBlockBorder:     Colors.Border,
			CodeBlockRadius:     6,
			CodeBlockPadding:    0.65,
			TableBorder:         Colors.Border,
			TableHeader:         Colors.Surface,
		},
		OnLink: func(dest string) {
			a.openMarkdownLink(dest)
		},
		CodeBlock: func(c *ui.Context, b *markdown.CodeBlockView) {
			codeText := b.Code()
			langLabel := b.Language
			if langLabel == "" {
				langLabel = "code"
			}
			ui.Column(c).FillWidth().MinWidth(0).Radius(6).Background(Colors.EditorBg).Border(1, Colors.Border).Clip().Children(func() {
				ui.Row(c).FillWidth().Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).
					Background(Colors.TabBar).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
					Children(func() {
						ui.Text(c, langLabel).Font("monospace").FontSize(10).TextColor(Colors.TextMuted).Grow(1).NoWrap()
						if zedGhostBtn(c, nil, "Copy", false).Tooltip("Copy code snippet to clipboard").Clicked() {
							mygo.Clipboard.WriteText(codeText)
							a.queueToast("Copied Snippet", langLabel+" block copied.", false)
						}
						if a.CurrentTab() != nil {
							if zedGhostBtn(c, nil, "Insert", false).Tooltip("Insert code at cursor in active editor tab").Clicked() {
								if tab := a.CurrentTab(); tab != nil && tab.Editor != nil {
									off := tab.Editor.Buffer.Offset(tab.Editor.CursorPos())
									tab.Editor.Buffer.Edit(editor.Edit{Start: off, End: off, Text: codeText})
									a.SyncActiveTabEdits(tab)
									a.queueToast("Inserted Code", "Added snippet to "+tab.Name, false)
								}
							}
						}
					})
				ui.Box(c).FillWidth().MinWidth(0).Padding(6, 8).Children(func() {
					b.Body(c)
				})
			})
		},
	}
	a.Agent.MarkdownOpts = opts
	return opts
}

// openMarkdownLink opens file:// or workspace paths directly inside lioside's editor (with #L line jump!),
// or opens http(s) URLs in the system browser.
func (a *App) openMarkdownLink(dest string) {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return
	}
	if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
		openExternalURL(dest)
		return
	}

	lineNum := 1
	filePath := dest
	if strings.HasPrefix(dest, "file://") {
		if u, err := url.Parse(dest); err == nil {
			filePath = u.Path
			if frag := strings.TrimPrefix(u.Fragment, "L"); frag != "" {
				if idx := strings.IndexAny(frag, "-,"); idx > 0 {
					frag = frag[:idx]
				}
				if n, err := strconv.Atoi(frag); err == nil && n > 0 {
					lineNum = n
				}
			}
		}
	} else {
		// Handle path:line notation (e.g. src/main.cpp:12 or /abs/path/file.h:5)
		if idx := strings.LastIndex(filePath, ":"); idx > 1 {
			if n, err := strconv.Atoi(filePath[idx+1:]); err == nil && n > 0 {
				lineNum = n
				filePath = filePath[:idx]
			}
		}
		if !filepath.IsAbs(filePath) && a.ProjectDir != "" {
			filePath = filepath.Join(a.ProjectDir, filePath)
		}
	}
	if st, err := os.Stat(filePath); err == nil && !st.IsDir() {
		a.OpenFileAt(filePath, lineNum-1, 0)
	}
}

func (a *App) renderAgentMarkdown(c *ui.Context, raw string, streaming bool) {
	opts := a.ensureAgentMarkdownOpts()
	ui.Box(c).FillWidth().MinWidth(0).Padding(1, 2).Clip().Children(func() {
		if streaming {
			markdown.Stream(c, raw, opts).FillWidth().MinWidth(0)
		} else {
			markdown.View(c, raw, opts).FillWidth().MinWidth(0)
		}
	})
}

// compactToolTitle keeps long ACP tool paths readable inside narrow sidebars while full details remain in expand view.
func compactToolTitle(title, kind string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return kind
	}
	if strings.Contains(t, "/mcp/lioside/") {
		if idx := strings.LastIndex(t, "/"); idx >= 0 && idx+1 < len(t) {
			return "MCP: " + strings.TrimSuffix(t[idx+1:], ".json")
		}
	}
	if len(t) > 56 {
		return t[:53] + "…"
	}
	return t
}
