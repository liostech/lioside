package ide

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/lioslab"
	"github.com/liostech/lioside/internal/sim"
)

// LioslabCloudState tracks the connected Lioslab account, shared AI credits, Share links, and store.lioslab.dev.
type LioslabCloudState struct {
	Client *lioslab.Client

	// Auth & Shared Credit Wallet
	AuthLoading      bool
	AuthCancel       context.CancelFunc
	Authenticated    bool
	User             *lioslab.UserInfo
	Plan             string
	Credits          lioslab.CreditBalance
	FXRate           float64
	AuthError        string
	AccountModalOpen bool
	ManualTokenInput string

	// Share to lioslab.dev (/api/share -> /s/<id>)
	ShareModalOpen bool
	ShareTitle     string
	ShareDesc      string
	ShareRunning   bool
	ShareURL       string
	ShareError     string

	// Lioslab Store & Library (store.lioslab.dev)
	StoreModalOpen bool
	StoreTab       int // 0 = Browse Store, 1 = My Library, 2 = Publish Current Project
	StoreQuery     string
	StoreFreeOnly  bool
	StoreLoading   bool
	StoreItems     []lioslab.StoreItem
	StoreLibrary   []lioslab.StoreItem
	StoreError     string

	// Publish to store.lioslab.dev form
	PubTitle    string
	PubSummary  string
	PubDesc     string
	PubCategory string
	PubPriceIDR string
	PubRunning  bool
	PubResult   *lioslab.PublishResult
	PubError    string
}

func newLioslabCloudState(labOrigin, storeOrigin, token string) *LioslabCloudState {
	return &LioslabCloudState{
		Client:      lioslab.NewClient(labOrigin, storeOrigin, token),
		Plan:        "free",
		FXRate:      16800,
		PubCategory: "IoT",
		PubPriceIDR: "0",
	}
}

// RefreshLioslabAccountAsync fetches /api/me & live AI credit balance in the background.
func (a *App) RefreshLioslabAccountAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil {
		return
	}
	if a.Cloud.Client.Token() == "" {
		a.updateUI(func() {
			a.Cloud.Authenticated = false
			a.Cloud.User = nil
			a.Cloud.Credits = lioslab.CreditBalance{}
		})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		me, err := a.Cloud.Client.FetchMe(ctx)
		a.updateUI(func() {
			if err != nil {
				a.Cloud.AuthError = err.Error()
				return
			}
			a.Cloud.AuthError = ""
			a.Cloud.Authenticated = me.Authenticated
			a.Cloud.User = me.User
			if me.Plan != "" {
				a.Cloud.Plan = me.Plan
			}
			a.Cloud.Credits = me.Credits
			if me.FXRate > 0 {
				a.Cloud.FXRate = me.FXRate
			}
			a.RefreshAgentProviders()
		})
	}()
}

// StartLioslabLoginAsync launches 1-click browser sign-in via lioslab.dev/api/auth/desktop.
func (a *App) StartLioslabLoginAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil {
		return
	}
	if a.Cloud.AuthCancel != nil {
		a.Cloud.AuthCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	a.Cloud.AuthCancel = cancel
	a.Cloud.AuthLoading = true
	a.Cloud.AuthError = ""

	go func() {
		defer cancel()
		tok, me, err := a.Cloud.Client.DesktopLogin(ctx, openExternalURL)
		a.updateUI(func() {
			a.Cloud.AuthLoading = false
			a.Cloud.AuthCancel = nil
			if err != nil {
				if ctx.Err() != context.Canceled {
					a.Cloud.AuthError = err.Error()
				}
				return
			}
			a.Cloud.AuthError = ""
			a.Cloud.Authenticated = me.Authenticated
			a.Cloud.User = me.User
			if me.Plan != "" {
				a.Cloud.Plan = me.Plan
			}
			a.Cloud.Credits = me.Credits
			if me.FXRate > 0 {
				a.Cloud.FXRate = me.FXRate
			}
			a.Prefs.LioslabToken = tok
			a.SaveAppState()
			a.RefreshAgentProviders()
			if a.Agent != nil && a.Agent.ActiveID == "lioslab" {
				a.ConnectAgentAsync()
			}
			name := "Lioslab Account"
			if me.User != nil && me.User.Name != "" {
				name = me.User.Name
			}
			a.queueToast("Signed in to Lioslab", fmt.Sprintf("%s · Balance %s", name, lioslab.FormatCreditsIDR(me.Credits.Total)), false)
		})
	}()
}

// CancelLioslabLogin aborts an in-progress browser sign-in flow.
func (a *App) CancelLioslabLogin() {
	if a.Cloud != nil && a.Cloud.AuthCancel != nil {
		a.Cloud.AuthCancel()
		a.Cloud.AuthCancel = nil
		a.Cloud.AuthLoading = false
	}
}

// ApplyLioslabManualTokenAsync validates a manually pasted Lioslab session token.
func (a *App) ApplyLioslabManualTokenAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil {
		return
	}
	tok := strings.TrimSpace(a.Cloud.ManualTokenInput)
	if tok == "" {
		return
	}
	a.Cloud.AuthLoading = true
	a.Cloud.AuthError = ""
	a.Cloud.Client.SetToken(tok)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		me, err := a.Cloud.Client.FetchMe(ctx)
		a.updateUI(func() {
			a.Cloud.AuthLoading = false
			if err != nil || !me.Authenticated {
				a.Cloud.Client.SetToken(a.Prefs.LioslabToken)
				if err != nil {
					a.Cloud.AuthError = err.Error()
				} else {
					a.Cloud.AuthError = "Token is invalid or expired"
				}
				return
			}
			a.Cloud.ManualTokenInput = ""
			a.Cloud.Authenticated = true
			a.Cloud.User = me.User
			a.Cloud.Plan = me.Plan
			a.Cloud.Credits = me.Credits
			if me.FXRate > 0 {
				a.Cloud.FXRate = me.FXRate
			}
			a.Prefs.LioslabToken = tok
			a.SaveAppState()
			a.RefreshAgentProviders()
			if a.Agent != nil && a.Agent.ActiveID == "lioslab" {
				a.ConnectAgentAsync()
			}
			a.queueToast("Lioslab Connected", lioslab.FormatCreditsIDR(me.Credits.Total)+" balance ready", false)
		})
	}()
}

// LogoutLioslabAsync revokes the stored Lioslab session token and disconnects Lioslab AI.
func (a *App) LogoutLioslabAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_ = a.Cloud.Client.Logout(ctx)
		a.updateUI(func() {
			a.Cloud.Authenticated = false
			a.Cloud.User = nil
			a.Cloud.Plan = "free"
			a.Cloud.Credits = lioslab.CreditBalance{}
			a.Cloud.StoreLibrary = nil
			a.Prefs.LioslabToken = ""
			a.SaveAppState()
			a.RefreshAgentProviders()
			if a.Agent != nil && a.Agent.ActiveID == "lioslab" {
				a.DisconnectAgent()
			}
			a.queueToast("Signed Out", "Disconnected from Lioslab account.", false)
		})
	}()
}

// OpenShareProjectModal opens the 1-click Lioslab Share dialog prefilled from the active workspace.
func (a *App) OpenShareProjectModal() {
	if a.Cloud == nil {
		return
	}
	if a.Cloud.ShareTitle == "" {
		if a.ProjectName != "" {
			a.Cloud.ShareTitle = a.ProjectName
		} else {
			a.Cloud.ShareTitle = "My Lioside Project"
		}
	}
	a.Cloud.ShareError = ""
	a.Cloud.ShareModalOpen = true
}

// CreateProjectShareAsync uploads the active project + circuit + 3D scene to lioslab.dev/api/share.
func (a *App) CreateProjectShareAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil || a.Cloud.ShareRunning {
		return
	}
	title := strings.TrimSpace(a.Cloud.ShareTitle)
	if title == "" {
		title = "Lioside Project"
	}
	desc := strings.TrimSpace(a.Cloud.ShareDesc)
	projDir := a.ProjectDir
	var diag *sim.Diagram
	var sceneCode string
	if a.Sim != nil {
		if a.Sim.Bench != nil {
			diag = a.Sim.Bench.Diagram
		}
		a.Sim.mu.Lock()
		if a.Sim.Scene3D != nil {
			sceneCode = a.Sim.Scene3D.Code
		}
		a.Sim.mu.Unlock()
	}

	a.Cloud.ShareRunning = true
	a.Cloud.ShareError = ""
	a.Cloud.ShareURL = ""

	go func() {
		payload := lioslab.BuildSharePayload(projDir, diag, sceneCode)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := a.Cloud.Client.CreateShare(ctx, lioslab.ShareInput{
			Title:       title,
			Description: desc,
			Payload:     payload,
		})
		a.updateUI(func() {
			a.Cloud.ShareRunning = false
			if err != nil {
				a.Cloud.ShareError = err.Error()
				return
			}
			a.Cloud.ShareURL = res.URL
			mygo.Clipboard.WriteText(res.URL)
			a.queueToast("Share Link Created", res.URL+" (copied to clipboard)", false)
		})
	}()
}

// OpenLioslabStoreModal opens the Lioslab Store browser / library / publish modal.
func (a *App) OpenLioslabStoreModal(tab int) {
	if a.Cloud == nil {
		return
	}
	a.Cloud.StoreTab = tab
	if a.Cloud.PubTitle == "" && a.ProjectName != "" {
		a.Cloud.PubTitle = a.ProjectName
	}
	a.Cloud.StoreModalOpen = true
	if tab == 0 || tab == 1 {
		a.RefreshStoreCatalogAsync()
	}
}

// RefreshStoreCatalogAsync loads listings from store.lioslab.dev (and My Library when signed in).
func (a *App) RefreshStoreCatalogAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil || a.Cloud.StoreLoading {
		return
	}
	q := a.Cloud.StoreQuery
	freeOnly := a.Cloud.StoreFreeOnly
	authed := a.Cloud.Authenticated
	a.Cloud.StoreLoading = true
	a.Cloud.StoreError = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		items, err := a.Cloud.Client.ListStoreItems(ctx, q, "", "", freeOnly)
		var lib []lioslab.StoreItem
		if authed {
			lib, _ = a.Cloud.Client.ListLibrary(ctx)
		}
		a.updateUI(func() {
			a.Cloud.StoreLoading = false
			if err != nil {
				a.Cloud.StoreError = err.Error()
				return
			}
			a.Cloud.StoreItems = items
			if authed {
				a.Cloud.StoreLibrary = lib
			}
		})
	}()
}

// CloneStoreItemAsync fetches a store listing's unlocked source & circuit and opens it locally in Lioside.
func (a *App) CloneStoreItemAsync(slug string) {
	if a.Cloud == nil || a.Cloud.Client == nil || strings.TrimSpace(slug) == "" {
		return
	}
	a.Cloud.StoreLoading = true
	a.Cloud.StoreError = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		detail, err := a.Cloud.Client.GetStoreItem(ctx, slug)
		if err != nil {
			a.updateUI(func() {
				a.Cloud.StoreLoading = false
				a.Cloud.StoreError = err.Error()
			})
			return
		}
		home, _ := os.UserHomeDir()
		baseDir := filepath.Join(home, "LiosideProjects", "store")
		destDir := filepath.Join(baseDir, slug)
		if err := lioslab.MaterializeStoreProject(destDir, detail); err != nil {
			a.updateUI(func() {
				a.Cloud.StoreLoading = false
				a.Cloud.StoreError = err.Error()
			})
			return
		}
		a.updateUI(func() {
			a.Cloud.StoreLoading = false
			a.Cloud.StoreModalOpen = false
			a.OpenProject(destDir)
			a.queueToast("Opened Store Project", detail.DisplayTitle()+" → "+destDir, false)
		})
	}()
}

// PublishProjectToStoreAsync packages, auto-verifies, and lists the current project on store.lioslab.dev.
func (a *App) PublishProjectToStoreAsync() {
	if a.Cloud == nil || a.Cloud.Client == nil || a.Cloud.PubRunning {
		return
	}
	if !a.Cloud.Authenticated {
		a.Cloud.PubError = "Sign in with your Lioslab account first to publish listings on store.lioslab.dev."
		return
	}
	title := strings.TrimSpace(a.Cloud.PubTitle)
	summary := strings.TrimSpace(a.Cloud.PubSummary)
	if len(title) < 4 {
		a.Cloud.PubError = "Title must be at least 4 characters."
		return
	}
	if len(summary) < 10 {
		a.Cloud.PubError = "Summary must be at least 10 characters."
		return
	}
	priceIDR, _ := strconv.Atoi(strings.TrimSpace(a.Cloud.PubPriceIDR))
	if priceIDR < 0 {
		priceIDR = 0
	}
	desc := strings.TrimSpace(a.Cloud.PubDesc)
	cat := strings.TrimSpace(a.Cloud.PubCategory)
	if cat == "" {
		cat = "IoT"
	}
	projDir := a.ProjectDir
	var diag *sim.Diagram
	var sceneCode string
	if a.Sim != nil {
		if a.Sim.Bench != nil {
			diag = a.Sim.Bench.Diagram
		}
		a.Sim.mu.Lock()
		if a.Sim.Scene3D != nil {
			sceneCode = a.Sim.Scene3D.Code
		}
		a.Sim.mu.Unlock()
	}

	a.Cloud.PubRunning = true
	a.Cloud.PubError = ""
	a.Cloud.PubResult = nil

	go func() {
		kind, payload := lioslab.BuildMarketPayload(projDir, diag, sceneCode)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := a.Cloud.Client.PublishListing(ctx, lioslab.CreateListingInput{
			Kind:          kind,
			Category:      cat,
			TitleID:       title,
			TitleEN:       title,
			SummaryID:     summary,
			SummaryEN:     summary,
			DescriptionMD: desc,
			PriceIDR:      priceIDR,
			Payload:       payload,
		})
		a.updateUI(func() {
			a.Cloud.PubRunning = false
			if err != nil {
				a.Cloud.PubError = err.Error()
				return
			}
			a.Cloud.PubResult = &res
			if res.Item.URL != "" {
				mygo.Clipboard.WriteText(res.Item.URL)
			}
			a.queueToast("Published to Lioslab Store!", res.Item.DisplayTitle()+" is live on store.lioslab.dev", false)
		})
	}()
}

// renderLioslabModals renders the Lioslab Account/Credits, Share Project, and Store/Publish dialogs.
func (a *App) renderLioslabModals(c *ui.Context) {
	if a.Cloud == nil {
		return
	}
	a.renderLioslabAccountDialog(c)
	a.renderLioslabShareDialog(c)
	a.renderLioslabStoreDialog(c)
}

func (a *App) renderLioslabAccountDialog(c *ui.Context) {
	cl := a.Cloud
	ui.DialogBase(c, &cl.AccountModalOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(480).Radius(8).Background(Colors.EditorBg).Border(1, Colors.Border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Height(42).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icSparkles).FontSize(14).TextColor(Colors.Accent)
							ui.Text(c, "Lioslab Account & AI Credits").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if cl.Authenticated {
								statusChip(c, strings.ToUpper(cl.Plan), Colors.SuccessBg, Colors.Success)
							} else {
								statusChip(c, "Not Signed In", Colors.Surface, Colors.TextDim)
							}
							if zedIconBtn(c, icClose, "Close", false).Clicked() {
								cl.AccountModalOpen = false
							}
						})

					ui.Column(c).FillWidth().Padding(16).Gap(12).Children(func() {
						if cl.Authenticated && cl.User != nil {
							ui.Column(c).FillWidth().Padding(12).Gap(6).Radius(6).
								Background(Colors.Dock).Border(1, Colors.Border).
								Children(func() {
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c, cl.User.Name).FontSize(13.5).FontWeight(600).TextColor(Colors.Text).Grow(1)
										if compactBtn(c, "Refresh", false).Clicked() {
											a.RefreshLioslabAccountAsync()
										}
									})
									ui.Text(c, cl.User.Email).Font(a.MonoFont()).FontSize(11).TextColor(Colors.TextMuted)
								})

							// Shared Credit Wallet Card
							ui.Column(c).FillWidth().Padding(12).Gap(6).Radius(6).
								Background(Colors.Dock).Border(1, Colors.Border).
								Children(func() {
									ui.Text(c, "SHARED AI CREDIT BALANCE (LIOSLAB.DEV)").FontSize(10).FontWeight(700).TextColor(Colors.TextDim)
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c, lioslab.FormatCreditsIDR(cl.Credits.Total)).FontSize(18).Bold().TextColor(Colors.Accent)
										ui.Text(c, fmt.Sprintf("(~$%.2f USD)", lioslab.CreditsUSD(cl.Credits.Total, cl.FXRate))).FontSize(11.5).TextColor(Colors.TextMuted).Grow(1)
										if accentPill(c, "Top Up ↗", Colors.AccentBg, Colors.Accent, false).Padding(0, 12).Clicked() {
											openExternalURL(cl.Client.TopUpURL())
										}
									})
									ui.Text(c, fmt.Sprintf("Monthly: %s · Top-up: %s · Shared across lioslab.dev & Lioside",
										lioslab.FormatCreditsIDR(cl.Credits.Monthly), lioslab.FormatCreditsIDR(cl.Credits.Topup))).
										FontSize(10.5).TextColor(Colors.TextDim)
								})

							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								if zedGhostBtn(c, nil, "Share Project…", false).Clicked() {
									cl.AccountModalOpen = false
									a.OpenShareProjectModal()
								}
								if zedGhostBtn(c, nil, "Lioslab Store…", false).Clicked() {
									cl.AccountModalOpen = false
									a.OpenLioslabStoreModal(0)
								}
								ui.Box(c).Grow(1)
								if accentPill(c, "Sign Out", Colors.DangerBg, Colors.Danger, false).Padding(0, 12).Clicked() {
									a.LogoutLioslabAsync()
								}
							})
						} else {
							ui.Text(c, "Connect your lioslab.dev account so Lioside's default AI assistant uses your shared Lioslab credit balance, and unlock 1-click Share & store.lioslab.dev publishing.").
								FontSize(12).TextColor(Colors.TextMuted)

							if cl.AuthLoading {
								ui.Row(c).FillWidth().Padding(10).Gap(8).Radius(6).Background(Colors.Dock).Border(1, Colors.Border).AlignItems(ui.Center).Children(func() {
									ui.Spinner(c).FontSize(12).TextColor(Colors.Accent).Label("Waiting for browser sign-in")
									ui.Text(c, "Complete sign-in in your browser…").FontSize(12).TextColor(Colors.Text).Grow(1)
									if compactBtn(c, "Cancel", false).Clicked() {
										a.CancelLioslabLogin()
									}
								})
							} else {
								if accentPill(c, "Sign in with Lioslab (Browser) ↗", Colors.Accent, ui.RGB(20, 24, 30), false).
									FillWidth().Height(34).Clicked() {
									a.StartLioslabLoginAsync()
								}
							}

							ui.Column(c).FillWidth().Gap(5).PaddingTop(4).Children(func() {
								fieldLabel(c, "Or paste Lioslab Session Token manually")
								ui.Row(c).FillWidth().Gap(6).Children(func() {
									inp := ui.TextInput(c, &cl.ManualTokenInput).Placeholder("Bearer session token…").Grow(1)
									if inp.Submitted() {
										a.ApplyLioslabManualTokenAsync()
									}
									if compactBtn(c, "Connect", false).Clicked() {
										a.ApplyLioslabManualTokenAsync()
									}
								})
							})
						}

						if cl.AuthError != "" {
							ui.Text(c, cl.AuthError).FontSize(11).TextColor(Colors.Danger)
						}
					})
				})
			})
	})
}

func (a *App) renderLioslabShareDialog(c *ui.Context) {
	cl := a.Cloud
	ui.DialogBase(c, &cl.ShareModalOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(500).Radius(8).Background(Colors.EditorBg).Border(1, Colors.Border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Height(42).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icShare).FontSize(13).TextColor(Colors.Accent)
							ui.Text(c, "Share Project on lioslab.dev").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if zedIconBtn(c, icClose, "Close", false).Clicked() {
								cl.ShareModalOpen = false
							}
						})

					ui.Column(c).FillWidth().Padding(16).Gap(10).Children(func() {
						ui.Text(c, "Creates a short lioslab.dev/s/... link bundling your firmware files, 2D wiring (lioslab.json), and 3D scene.tsx.").
							FontSize(11.5).TextColor(Colors.TextMuted)
						fieldLabel(c, "Project Title")
						ui.TextInput(c, &cl.ShareTitle).Placeholder("ESP32-S3 Smart Sensor").FillWidth()
						fieldLabel(c, "Short Description")
						ui.TextInput(c, &cl.ShareDesc).Placeholder("What does this firmware + circuit do?").FillWidth()

						if cl.ShareURL != "" {
							ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(6).
								Background(Colors.SuccessBg).Border(1, ui.RGBA(152, 195, 121, 0.4)).
								Children(func() {
									ui.Text(c, "Share Link Ready:").FontSize(11).FontWeight(600).TextColor(Colors.Success)
									ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Text(c, cl.ShareURL).Font(a.MonoFont()).FontSize(11).TextColor(Colors.Text).Grow(1)
										if compactBtn(c, "Copy", false).Clicked() {
											mygo.Clipboard.WriteText(cl.ShareURL)
											a.queueToast("Copied", cl.ShareURL, false)
										}
										if compactBtn(c, "Open ↗", false).Clicked() {
											openExternalURL(cl.ShareURL)
										}
									})
								})
						}
						if cl.ShareError != "" {
							ui.Text(c, cl.ShareError).FontSize(11).TextColor(Colors.Danger)
						}
					})

					ui.Row(c).FillWidth().Padding(10, 16).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
						Children(func() {
							if zedGhostBtn(c, nil, "List on Store instead…", false).Clicked() {
								cl.ShareModalOpen = false
								a.OpenLioslabStoreModal(2)
							}
							ui.Box(c).Grow(1)
							if zedGhostBtn(c, nil, "Close", false).Clicked() {
								cl.ShareModalOpen = false
							}
							lbl := "Create Share Link"
							if cl.ShareRunning {
								lbl = "Uploading…"
							}
							if accentPill(c, lbl, Colors.Accent, ui.RGB(20, 24, 30), cl.ShareRunning).Padding(0, 14).Clicked() {
								a.CreateProjectShareAsync()
							}
						})
				})
			})
	})
}

func (a *App) renderLioslabStoreDialog(c *ui.Context) {
	cl := a.Cloud
	ui.DialogBase(c, &cl.StoreModalOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(680).Height(540).Radius(8).Background(Colors.EditorBg).Border(1, Colors.Border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Column(c).Fill().Children(func() {
					// Header
					ui.Row(c).FillWidth().Height(42).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).Shrink(0).
						Children(func() {
							ui.Icon(c, icPackage).FontSize(14).TextColor(Colors.Accent)
							ui.Text(c, "Lioslab Store").FontSize(13).FontWeight(600).TextColor(Colors.Text)
							ui.Text(c, "store.lioslab.dev").Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextDim).Grow(1)
							if compactBtn(c, "Open Web ↗", false).Clicked() {
								openExternalURL(cl.Client.StoreOrigin())
							}
							if zedIconBtn(c, icClose, "Close", false).Clicked() {
								cl.StoreModalOpen = false
							}
						})

					// 3 Tabs: Browse | My Library | Publish Project
					ui.Row(c).FillWidth().Height(32).Padding(0, 14).Gap(6).AlignItems(ui.Center).
						Background(Colors.TabBar).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).Shrink(0).
						Children(func() {
							tabs := []struct {
								idx int
								lbl string
							}{
								{0, "Browse Store"},
								{1, "My Library"},
								{2, "Publish Current Project"},
							}
							for _, tb := range tabs {
								if zedGhostBtn(c, nil, tb.lbl, cl.StoreTab == tb.idx).Clicked() {
									cl.StoreTab = tb.idx
									if tb.idx == 0 || tb.idx == 1 {
										a.RefreshStoreCatalogAsync()
									}
								}
							}
							ui.Box(c).Grow(1)
							if cl.Authenticated && cl.User != nil {
								ui.Text(c, cl.User.Name).FontSize(11).TextColor(Colors.TextMuted)
							} else if compactBtn(c, "Sign in…", false).Clicked() {
								cl.AccountModalOpen = true
							}
						})

					// Body
					if cl.StoreTab == 2 {
						a.renderStorePublishTab(c)
					} else {
						a.renderStoreCatalogTab(c)
					}
				})
			})
	})
}

func (a *App) renderStoreCatalogTab(c *ui.Context) {
	cl := a.Cloud
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(12, 16).Gap(10).Children(func() {
		if cl.StoreTab == 0 {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				inp := ui.TextInput(c, &cl.StoreQuery).Placeholder("Search ESP32, robotics, sensors, IoT kits…").Grow(1)
				if inp.Submitted() {
					a.RefreshStoreCatalogAsync()
				}
				if zedGhostBtn(c, nil, "Free Only", cl.StoreFreeOnly).Clicked() {
					cl.StoreFreeOnly = !cl.StoreFreeOnly
					a.RefreshStoreCatalogAsync()
				}
				if compactBtn(c, "Search", false).Clicked() {
					a.RefreshStoreCatalogAsync()
				}
			})
		}

		if cl.StoreError != "" {
			ui.Text(c, cl.StoreError).FontSize(11.5).TextColor(Colors.Danger)
		}

		items := cl.StoreItems
		if cl.StoreTab == 1 {
			if !cl.Authenticated {
				ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "Sign in with your Lioslab account to view your purchased & saved projects.").FontSize(12).TextColor(Colors.TextMuted)
					if accentPill(c, "Sign in with Lioslab", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 14).Clicked() {
						cl.AccountModalOpen = true
					}
				})
				return
			}
			items = cl.StoreLibrary
		}

		if cl.StoreLoading {
			ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Spinner(c).FontSize(13).TextColor(Colors.Accent).Label("Loading store")
				ui.Text(c, "Loading from store.lioslab.dev…").FontSize(12).TextColor(Colors.TextMuted)
			})
			return
		}

		if len(items) == 0 {
			ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "No listings found.").FontSize(12).TextColor(Colors.TextMuted)
			})
			return
		}

		ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				for _, it := range items {
					item := it
					ui.Row(c).Key(item.Slug).FillWidth().Padding(10, 12).Gap(10).Radius(6).
						Background(Colors.Dock).Border(1, Colors.Border).AlignItems(ui.Center).
						Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, item.DisplayTitle()).FontSize(12.5).FontWeight(600).TextColor(Colors.Text).NoWrap().Ellipsis("…")
									if item.BoardOrModel != "" {
										statusChip(c, item.BoardOrModel, Colors.Surface, Colors.TextMuted)
									}
									if item.Has3D {
										statusChip(c, "3D", Colors.AccentBg, Colors.Accent)
									}
								})
								if sum := item.DisplaySummary(); sum != "" {
									ui.Text(c, sum).FontSize(11).TextColor(Colors.TextMuted).NoWrap().Ellipsis("…")
								}
								priceStr := "Free"
								if item.PriceIDR > 0 {
									priceStr = lioslab.FormatCreditsIDR(int64(item.PriceIDR) * 100)
								}
								meta := priceStr
								if item.SellerName != "" {
									meta += " · by " + item.SellerName
								}
								ui.Text(c, meta).Font(a.MonoFont()).FontSize(10).TextColor(Colors.TextDim)
							})
							ui.Row(c).Gap(6).Shrink(0).Children(func() {
								if item.PriceIDR == 0 || item.Purchased {
									if accentPill(c, "Open in Lioside", Colors.AccentBg, Colors.Accent, false).Padding(0, 10).Clicked() {
										a.CloneStoreItemAsync(item.Slug)
									}
								} else if compactBtn(c, "View on Store ↗", false).Clicked() {
									openExternalURL(item.URL)
								}
							})
						})
				}
			})
		})
	})
}

func (a *App) renderStorePublishTab(c *ui.Context) {
	cl := a.Cloud
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(14, 16).Gap(9).Children(func() {
		ui.Text(c, "Publish your current PlatformIO firmware, 2D wiring (lioslab.json), and 3D scene.tsx directly to store.lioslab.dev (free listing fee, Auto-Verified).").
			FontSize(11.5).TextColor(Colors.TextMuted)

		if !cl.Authenticated {
			ui.Row(c).FillWidth().Padding(10).Gap(8).Radius(6).Background(Colors.WarningBg).Border(1, Colors.Warning).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Sign in with Lioslab to publish listings.").FontSize(11.5).TextColor(Colors.Warning).Grow(1)
				if compactBtn(c, "Sign in…", false).Clicked() {
					cl.AccountModalOpen = true
				}
			})
		}

		fieldLabel(c, "Listing Title (min 4 chars)")
		ui.TextInput(c, &cl.PubTitle).Placeholder("ESP32-S3 Autonomous Obstacle Rover").FillWidth()

		fieldLabel(c, "Short Summary (min 10 chars)")
		ui.TextInput(c, &cl.PubSummary).Placeholder("Ready-to-run PlatformIO firmware + 2D schematic + 3D physics world").FillWidth()

		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				fieldLabel(c, "Category")
				ui.TextInput(c, &cl.PubCategory).Placeholder("IoT / Robotics / Display / Sensor").FillWidth()
			})
			ui.Column(c).Width(160).Gap(4).Children(func() {
				fieldLabel(c, "Price IDR (0 = Free)")
				ui.TextInput(c, &cl.PubPriceIDR).Placeholder("0").FillWidth()
			})
		})

		fieldLabel(c, "Detailed Description (Markdown, optional)")
		ui.TextInput(c, &cl.PubDesc).Placeholder("Wiring notes, pinout, and build instructions…").FillWidth()

		if cl.PubResult != nil {
			ui.Row(c).FillWidth().Padding(10).Gap(8).Radius(6).Background(Colors.SuccessBg).Border(1, ui.RGBA(152, 195, 121, 0.4)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Published: "+cl.PubResult.Item.URL).Font(a.MonoFont()).FontSize(11).TextColor(Colors.Success).Grow(1)
				if compactBtn(c, "Open ↗", false).Clicked() {
					openExternalURL(cl.PubResult.Item.URL)
				}
			})
		}
		if cl.PubError != "" {
			ui.Text(c, cl.PubError).FontSize(11).TextColor(Colors.Danger)
		}

		ui.Box(c).Grow(1)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c).Grow(1)
			lbl := "Verify & Publish to Store"
			if cl.PubRunning {
				lbl = "Verifying & Publishing…"
			}
			if accentPill(c, lbl, Colors.Accent, ui.RGB(20, 24, 30), cl.PubRunning || !cl.Authenticated).Padding(0, 16).Clicked() {
				a.PublishProjectToStoreAsync()
			}
		})
	})
}
