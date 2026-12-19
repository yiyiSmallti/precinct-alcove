package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// 语音输入 on the settings page: whether it is on, the key and how it is
// held, what recognizes a recording (a model on this computer, downloaded
// when asked, or an OpenAI-compatible service the user agreed to), the
// words it should know, and polishing by a model service.

// voiceForm is the settings' own state.
type voiceForm struct {
	asked  bool // the facts below were asked for
	engine string
	models []speech.ModelStatus
	mics   []speech.AudioDevice
	polish []app.SpeechCleanupService
	keySet bool // a key is kept for the service saved

	confirm     string // the download that asks first: a model's id, or voiceEngine
	engineGet   speech.ModelStatus
	engineStop  context.CancelFunc
	engineErr   string
	bin         string
	seeded      bool
	base, model string
	key         string
	saving      bool
	cloudErr    string
	term, heard string
	termErr     string
	polishPick  string // the service chosen, waiting for consent
	polishModel string
	cue, guide  string
}

const (
	voiceSection = "other:voice"
	voiceEngine  = "engine"
)

// openVoiceSettings shows the voice settings.
func (s *Shell) openVoiceSettings() {
	s.page, s.prefs.tab = PageSettings, tabOther
	s.setSectionOpen(voiceSection, true)
	s.voice.form.asked = false
}

// voiceLoaded takes the voice settings as read from disk.
func (s *Shell) voiceLoaded(cfg speech.Settings) {
	s.voice.cfg = cfg
	s.voice.form.asked = false
	if !cfg.Enabled && s.voice.dict != nil {
		s.voice.dict.Cancel()
	}
}

// saveVoice changes how voice input is set up, on this computer whichever
// device the window shows.
func (s *Shell) saveVoice(change func(*speech.Settings)) {
	change(&s.voice.cfg)
	if !s.voice.cfg.Enabled {
		s.cancelVoice()
	}
	if !s.isRemote() {
		s.settings.Voice = s.voice.cfg
		s.saveSettings(s.settings)
		return
	}
	cfg := s.voice.cfg
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		s.settingsSave.Lock()
		defer s.settingsSave.Unlock()
		if err := s.App.SaveVoice(cfg); err != nil {
			s.post(func() { s.notice = tx("无法保存语音设置：") + describe(err) })
		}
	}()
}

// askVoice reads what the settings show off the UI thread: the engine, the
// models, the microphones, the services, and whether a key is kept.
func (s *Shell) askVoice() {
	f := &s.voice.form
	if f.asked {
		return
	}
	f.asked = true
	cfg := s.voice.cfg.Normalized()
	go func() {
		engine, _ := s.App.SpeechEngine(cfg.WhisperBin)
		models := s.App.SpeechDownloader().ListStatuses()
		mics, _ := s.App.SpeechRecorder().Devices()
		polish, _ := s.App.SpeechCleanupServices()
		keySet := cfg.Cloud.ConsentedEndpoint != "" && s.App.SpeechKeySet(cfg.Cloud.BaseURL)
		s.post(func() {
			f.engine, f.models, f.mics, f.polish, f.keySet = engine, models, mics, polish, keySet
		})
	}()
}

// voiceSummary is the group's line while it is folded.
func (s *Shell) voiceSummary() string {
	cfg := s.voice.cfg.Normalized()
	switch {
	case !cfg.Enabled:
		return tx("未开启")
	case cfg.Engine == speech.EngineOpenAI:
		return tx("已开启 · 使用接口 ") + hostOf(cfg.Cloud.BaseURL)
	}
	return tx("已开启 · 在本机识别")
}

func (s *Shell) voiceSettings(c *ui.Context, pal *palette) {
	if s.App == nil {
		return
	}
	s.collapsibleGroup(c, pal, voiceSection, tx("语音输入"), s.voiceSummary(), false, func() { s.voiceRows(c, pal) })
}

// voiceChoice is a setting with a few values, saved as it is picked.
func (s *Shell) voiceChoice(c *ui.Context, pal *palette, label, cur string, ids, names []string, set func(*speech.Settings, string)) {
	prefRow(c, pal, tx(label), "", func() {
		i := max(slices.Index(ids, cur), 0)
		if segmentPick(c, pal, "voice-"+label, tx(label), &i, voiceTx(names)...) {
			s.saveVoice(func(v *speech.Settings) { set(v, ids[i]) })
		}
	})
}

// voiceTx is the names of a list's choices, as the window's language says them.
func voiceTx(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = tx(n)
	}
	return out
}

// voiceSelect is voiceChoice of many values, in a menu.
func (s *Shell) voiceSelect(c *ui.Context, pal *palette, label, cur string, ids, names []string, set func(*speech.Settings, string)) {
	prefRow(c, pal, tx(label), "", func() {
		names := voiceTx(names)
		pick := names[max(slices.Index(ids, cur), 0)]
		if ui.Select(c, &pick, names).Label(tx(label)).Width(240).Changed() {
			if i := slices.Index(names, pick); i >= 0 {
				s.saveVoice(func(v *speech.Settings) { set(v, ids[i]) })
			}
		}
	})
}

func (s *Shell) voiceToggle(c *ui.Context, pal *palette, label string, on bool, set func(*speech.Settings, bool)) {
	prefRow(c, pal, tx(label), "", func() {
		if toggle(c, &on).Label(tx(label)).Changed() {
			s.saveVoice(func(v *speech.Settings) { set(v, on) })
		}
	})
}

func (s *Shell) voiceRows(c *ui.Context, pal *palette) {
	cfg := s.voice.cfg.Normalized()
	s.voiceToggle(c, pal, tx("语音输入"), cfg.Enabled,
		func(v *speech.Settings, on bool) { v.Enabled = on })
	if !cfg.Enabled {
		return
	}
	s.askVoice()
	f := &s.voice.form
	if !f.seeded {
		f.seeded = true
		f.base, f.model, f.bin = cfg.Cloud.BaseURL, cfg.Cloud.Model, cfg.WhisperBin
		f.polishPick, f.polishModel = cfg.AICleanup.CredentialID, cfg.AICleanup.Model
		f.cue, f.guide = cfg.AICleanup.EffectiveCorrectionWord(), cfg.AICleanup.Instructions
	}

	ids, names := []string{}, []string{}
	for _, k := range voiceShortcuts {
		ids, names = append(ids, k.id), append(names, k.label())
	}
	ids, names = append(ids, speech.NoShortcut), append(names, "不用快捷键")
	s.voiceSelect(c, pal, "快捷键", cfg.Shortcut, ids, names, func(v *speech.Settings, id string) { v.Shortcut = id })
	s.voiceChoice(c, pal, "操作方式", cfg.Mode,
		[]string{speech.ModeAuto, speech.ModeHold, speech.ModeToggle}, []string{"自动", "按住说话", "点按切换"},
		func(v *speech.Settings, id string) { v.Mode = id })
	s.voiceChoice(c, pal, "识别方式", cfg.Engine,
		[]string{speech.EngineLocal, speech.EngineOpenAI}, []string{"在本机识别", "OpenAI 兼容接口"},
		func(v *speech.Settings, id string) { v.Engine = id })
	if cfg.Engine == speech.EngineOpenAI {
		s.voiceServiceRow(c, pal, cfg)
	} else {
		s.voiceEngineRow(c, pal, cfg)
		s.voiceModelRow(c, pal, cfg)
		s.voiceToggle(c, pal, "使用显卡加速", cfg.GPUEnabled(),
			func(v *speech.Settings, on bool) { v.UseGPU = &on })
		if speech.WhisperServer(f.engine) != "" {
			s.voiceSelect(c, pal, tx("识别模型留在内存里"), strconv.Itoa(cfg.KeepModelMinutes),
				[]string{"0", "5", "30", "-1"}, []string{tx("用完就卸载"), tx("5 分钟"), tx("30 分钟"), tx("直到退出 Alcove")},
				func(v *speech.Settings, id string) { v.KeepModelMinutes, _ = strconv.Atoi(id) })
		}
	}

	ids, names = nil, nil
	for _, l := range speech.Languages {
		ids, names = append(ids, l.Code), append(names, l.Label)
	}
	s.voiceSelect(c, pal, "说话的语言", cfg.Language, ids, names, func(v *speech.Settings, id string) { v.Language = id })

	ids, names = []string{""}, []string{"跟随系统"}
	for _, m := range f.mics {
		ids, names = append(ids, m.ID), append(names, m.Name)
	}
	if !slices.Contains(ids, cfg.Device) {
		ids, names = append(ids, cfg.Device), append(names, "已选的麦克风（未连接，暂用系统默认）")
	}
	s.voiceSelect(c, pal, "麦克风", cfg.Device, ids, names, func(v *speech.Settings, id string) { v.Device = id })

	secs := []int{0, 30, 60, 120}
	if !slices.Contains(secs, cfg.SilenceStopSeconds()) {
		secs = append(secs, cfg.SilenceStopSeconds())
	}
	ids, names = nil, nil
	for _, n := range secs {
		name := fmt.Sprintf(tx("%d 秒"), n)
		if n == 0 {
			name = tx("不自动停")
		}
		ids, names = append(ids, fmt.Sprint(n)), append(names, name)
	}
	s.voiceChoice(c, pal, "没声音时停止", fmt.Sprint(cfg.SilenceStopSeconds()), ids, names,
		func(v *speech.Settings, id string) {
			var n int
			fmt.Sscan(id, &n)
			v.StopAfterSilenceSeconds = &n
		})

	s.voiceToggle(c, pal, "去掉语气词", cfg.RemoveFillers(),
		func(v *speech.Settings, on bool) { v.RemoveFillerWords = &on })
	s.voiceWordsRow(c, pal, cfg)
	s.voiceToggle(c, pal, "提示工作区名", cfg.UseRepoNameHint(),
		func(v *speech.Settings, on bool) { v.RepoNameHint = &on })
	s.voicePolishRow(c, pal, cfg)
}

func voiceText(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted).MinWidth(0)
}

func voiceProblem(c *ui.Context, text string) {
	if text != "" {
		ui.Text(c, text).FontSize(12).TextColor(c.Theme().Danger).MinWidth(0).Selectable()
	}
}

func voiceColumn(c *ui.Context, rows func()) {
	ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(rows)
}

func voiceLine(c *ui.Context, row func()) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(row)
}

// voiceDownload is a download's question, with its size, and reports whether
// the user agreed to it.
func (s *Shell) voiceDownload(c *ui.Context, spec speech.ModelSpec) bool {
	f := &s.voice.form
	yes := false
	voiceText(c, fmt.Sprintf(tx("要从 %s 下载 %s，保存在这台电脑上，下载后会核对文件是否完好。"), hostOf(spec.URL), speech.FormatSize(spec.SizeBytes)))
	voiceLine(c, func() {
		if smallButton(c, btnPrimary, fmt.Sprintf(tx("下载 %s"), speech.FormatSize(spec.SizeBytes))).Clicked() {
			f.confirm, yes = "", true
		}
		if smallButton(c, btnSecondary, tx("不下载")).Clicked() {
			f.confirm = ""
		}
	})
	return yes
}

// voiceProgress is a download under way; it reports 取消.
func voiceProgress(c *ui.Context, st speech.ModelStatus) bool {
	stop := false
	voiceLine(c, func() {
		ui.Spinner(c)
		text := fmt.Sprintf(tx("正在下载 %d%%（%s / %s）"), st.Progress(), speech.FormatSize(st.Downloaded), speech.FormatSize(st.Spec.SizeBytes))
		if st.Status == speech.ModelVerifying {
			text = tx("正在校验…")
		}
		ui.Text(c, text).FontSize(12).FontFeatures("tnum").TextColor(c.Theme().TextMuted)
		stop = smallButton(c, btnSecondary, tx("取消下载")).Clicked()
	})
	return stop
}

const brewWhisper = "brew install whisper-cpp"

func (s *Shell) voiceEngineRow(c *ui.Context, pal *palette, cfg speech.Settings) {
	f := &s.voice.form
	prefBlock(c, pal, tx("识别程序"), tx("识别程序（whisper.cpp）"), "", func() {
		voiceColumn(c, func() {
			spec, canGet := speech.EngineSpec()
			switch {
			case f.engineStop != nil:
				if voiceProgress(c, f.engineGet) {
					f.engineStop()
				}
			case f.engine != "":
				voiceLine(c, func() {
					ui.Icon(c, icCheck).Size(14, 14).TextColor(pal.done).Shrink(0)
					ui.Text(c, shortDir(f.engine)).FontSize(12.5).SingleLine().Ellipsis("…").MinWidth(0).Selectable()
				})
			case canGet && f.confirm == voiceEngine:
				if s.voiceDownload(c, spec) {
					s.installEngine(spec)
				}
			case canGet:
				voiceLine(c, func() {
					if button(c, btnSecondary, fmt.Sprintf(tx("下载 whisper.cpp（%s）"), speech.FormatSize(spec.SizeBytes))).Clicked() {
						f.confirm, f.engineErr = voiceEngine, ""
					}
					s.voiceRecheck(c)
				})
			default:
				voiceText(c, tx("这台电脑上还没有。请在终端里运行下面的命令安装，然后点「重新检测」。"))
				voiceLine(c, func() {
					ui.Text(c, brewWhisper).FontSize(12.5).Font(pal.mono).Selectable()
					if smallButton(c, btnSecondary, tx("复制命令")).Clicked() {
						c.WriteClipboard(brewWhisper)
					}
					s.voiceRecheck(c)
				})
			}
			voiceProblem(c, f.engineErr)
			voiceLine(c, func() {
				textField(c, pal, &f.bin, btnM, true).Label(tx("自己的 whisper-cli 路径")).Placeholder(tx("已装在别处？填 whisper-cli 的完整路径")).Width(320).MaxWidthPercent(100)
				if usableButton(c, btnSecondary, tx("使用这个路径"), strings.TrimSpace(f.bin) != cfg.WhisperBin).Clicked() {
					s.setWhisperBin(strings.TrimSpace(f.bin))
				}
			})
		})
	})
}

func (s *Shell) voiceRecheck(c *ui.Context) {
	if button(c, btnSecondary, tx("重新检测")).Clicked() {
		s.voice.form.asked = false
	}
}

// setWhisperBin keeps the path of the user's own whisper-cli, once it is one.
func (s *Shell) setWhisperBin(path string) {
	f := &s.voice.form
	f.engineErr = ""
	if path != "" {
		if !filepath.IsAbs(path) {
			f.engineErr = tx("请填写完整路径")
			return
		}
		if _, err := s.App.SpeechEngine(path); err != nil {
			f.engineErr = tx(err.Error())
			return
		}
	}
	f.asked = false
	s.saveVoice(func(v *speech.Settings) { v.WhisperBin = path })
}

func (s *Shell) installEngine(spec speech.ModelSpec) {
	f := &s.voice.form
	ctx, cancel := context.WithCancel(context.Background())
	f.engineStop, f.engineErr, f.engineGet = cancel, "", speech.ModelStatus{Spec: spec, Status: speech.ModelDownloading}
	go func() {
		defer cancel()
		err := s.App.InstallSpeechEngine(ctx, func(st speech.ModelStatus) { s.post(func() { f.engineGet = st }) })
		s.post(func() {
			f.engineStop, f.asked = nil, false
			if err != nil && !errors.Is(err, context.Canceled) {
				f.engineErr = tx(err.Error())
			}
		})
	}()
}

func (s *Shell) voiceModelRow(c *ui.Context, pal *palette, cfg speech.Settings) {
	f := &s.voice.form
	t := c.Theme()
	prefBlock(c, pal, tx("识别模型"), tx("识别模型"), "", func() {
		voiceColumn(c, func() {
			for _, m := range f.models {
				ui.Column(c).Key("voice-model-" + m.Spec.ID).Gap(4).Children(func() {
					have := m.Status == speech.ModelReady
					voiceLine(c, func() {
						ui.Text(c, m.Spec.Name).FontSize(13)
						voiceText(c, speech.FormatSize(m.Spec.SizeBytes))
						if m.Spec.Recommended {
							tag(c, pal, tx("推荐"))
						}
						switch {
						case have && cfg.Model == m.Spec.ID:
							toneTag(c, pal, "done", tx("使用中"))
						case have:
							if smallButton(c, btnSecondary, tx("使用")).Label(fmt.Sprintf(tx("使用 %s"), m.Spec.Name)).Clicked() {
								s.saveVoice(func(v *speech.Settings) { v.Model = m.Spec.ID })
							}
						case m.Status == speech.ModelNotDownloaded && f.confirm != m.Spec.ID:
							if smallButton(c, btnSecondary, tx("下载")).Label(fmt.Sprintf(tx("下载 %s"), m.Spec.Name)).Clicked() {
								f.confirm = m.Spec.ID
							}
						case m.Status == speech.ModelError && f.confirm != m.Spec.ID:
							if smallButton(c, btnSecondary, tx("重新下载")).Label(fmt.Sprintf(tx("重新下载 %s"), m.Spec.Name)).Clicked() {
								f.confirm = m.Spec.ID
							}
						}
						if m.Path != "" && f.confirm != m.Spec.ID {
							key := "voice-model:" + m.Spec.ID
							label := tx("删除")
							if s.danger.waiting(key) {
								label = tx("确认删除")
							}
							if removalButton(c, label).Label(label+" "+m.Spec.Name).Clicked() && s.danger.press(key) {
								s.deleteVoiceModel(m.Spec.ID)
							}
						}
					})
					ui.Text(c, tx(m.Spec.Summary)).FontSize(11.5).TextColor(t.TextMuted)
					switch {
					case f.confirm == m.Spec.ID:
						if s.voiceDownload(c, m.Spec) {
							s.getVoiceModel(m.Spec.ID)
						}
					case m.Status == speech.ModelDownloading || m.Status == speech.ModelVerifying:
						if voiceProgress(c, m) {
							s.App.SpeechDownloader().Cancel(m.Spec.ID)
						}
					}
					voiceProblem(c, m.Error)
				})
			}
		})
	})
}

func (s *Shell) showModel(st speech.ModelStatus) {
	for i := range s.voice.form.models {
		if s.voice.form.models[i].Spec.ID == st.Spec.ID {
			s.voice.form.models[i] = st
		}
	}
}

// getVoiceModel downloads a model, and uses it when the one chosen is not
// there.
func (s *Shell) getVoiceModel(id string) {
	go func() {
		d := s.App.SpeechDownloader()
		err := d.Download(context.Background(), id, func(st speech.ModelStatus) { s.post(func() { s.showModel(st) }) })
		cur := ""
		s.now(func() { cur = s.voice.cfg.Normalized().Model })
		chosen, _ := d.Status(cur)
		s.post(func() {
			if err == nil && chosen.Status != speech.ModelReady {
				s.saveVoice(func(v *speech.Settings) { v.Model = id })
			}
		})
	}()
}

func (s *Shell) deleteVoiceModel(id string) {
	go func() {
		err := s.App.SpeechDownloader().Delete(id)
		s.post(func() {
			s.voice.form.asked = false
			if err != nil {
				s.notice = tx(err.Error())
			}
		})
	}()
}

// voiceServiceRow is the transcription service: nothing is sent to it before
// 同意并保存, and another address asks again.
func (s *Shell) voiceServiceRow(c *ui.Context, pal *palette, cfg speech.Settings) {
	f := &s.voice.form
	prefBlock(c, pal, tx("转写接口"), tx("转写接口"), "", func() {
		voiceColumn(c, func() {
			at, err := speech.NormalizeTranscriptionEndpoint(f.base)
			same := err == nil && at == cfg.Cloud.ConsentedEndpoint
			textField(c, pal, &f.base, btnM, true).Label(tx("接口地址")).Placeholder(speech.DefaultOpenAIBaseURL).Width(360).MaxWidthPercent(100)
			textField(c, pal, &f.model, btnM, true).Label(tx("转写模型")).Placeholder(speech.DefaultOpenAIModel).Width(360).MaxWidthPercent(100)
			hint := tx("API 密钥")
			if same && f.keySet {
				hint = tx("密钥已保存，留空就继续用它")
			}
			textField(c, pal, &f.key, btnM, true).Password().Label(tx("API 密钥")).Placeholder(hint).Width(360).MaxWidthPercent(100)
			if err != nil {
				voiceProblem(c, tx(err.Error()))
			}
			changed := !same || f.key != "" || strings.TrimSpace(f.model) != cfg.Cloud.Model
			voiceLine(c, func() {
				label := tx("同意并保存")
				if same {
					label = tx("保存")
				}
				if usableButton(c, btnPrimary, label, err == nil && changed && !f.saving).Clicked() && err == nil && changed && !f.saving {
					s.askVoiceService(hostOf(at), same)
				}
				if f.saving {
					ui.Spinner(c)
				}
				if cfg.Cloud.ConsentedEndpoint != "" && usableButton(c, btnSecondary, tx("撤回同意并删除密钥"), !f.saving).Clicked() && !f.saving {
					s.ask = &askBox{
						title: tx("撤回同意并删除密钥？"),
						body:  fmt.Sprintf(tx("之后不再把录音发送到 %s，保存的 API 密钥会从系统的凭据库里删除。再用时要重新填写密钥。"), hostOf(cfg.Cloud.ConsentedEndpoint)),
						ok:    tx("撤回并删除"),
						run:   s.forgetVoiceService,
					}
				}
			})
			if cfg.CloudConsented() {
				voiceText(c, fmt.Sprintf(tx("已同意把录音发送到 %s。"), hostOf(cfg.Cloud.ConsentedEndpoint)))
			}
			voiceProblem(c, f.cloudErr)
		})
	})
}

// askVoiceService saves the service. One the user has not agreed to says what
// goes there first.
func (s *Shell) askVoiceService(host string, agreed bool) {
	if agreed {
		s.saveVoiceService()
		return
	}
	s.ask = &askBox{
		title:   fmt.Sprintf(tx("把录音发送到 %s？"), host),
		body:    fmt.Sprintf(tx("语音输入时，你的录音、词表里的词和当前工作区的名字会发送到 %s，由它转成文字。密钥保存在系统的凭据库里，只会发给这个地址。"), host),
		ok:      tx("同意"),
		run:     s.saveVoiceService,
		consent: true,
	}
}

func (s *Shell) saveVoiceService() {
	f := &s.voice.form
	base, model, key := f.base, f.model, f.key
	f.saving, f.cloudErr = true, ""
	go func() {
		cloud, err := s.App.SaveSpeechService(context.Background(), base, model, key)
		s.post(func() {
			f.saving = false
			if err != nil {
				f.cloudErr = tx(err.Error())
				return
			}
			f.key, f.asked = "", false
			s.saveVoice(func(v *speech.Settings) { v.Cloud = cloud })
		})
	}()
}

func (s *Shell) forgetVoiceService() {
	f := &s.voice.form
	f.saving, f.cloudErr = true, ""
	// The consent goes first: whatever comes of the key, nothing is sent.
	s.saveVoice(func(v *speech.Settings) { v.Cloud.ConsentedEndpoint = "" })
	go func() {
		err := s.App.ForgetSpeechKey()
		s.post(func() {
			f.saving, f.key, f.keySet = false, "", false
			if err != nil {
				f.cloudErr = tx("删除密钥失败：") + err.Error()
			}
		})
	}()
}

func (s *Shell) voiceWordsRow(c *ui.Context, pal *palette, cfg speech.Settings) {
	f := &s.voice.form
	prefBlock(c, pal, tx("词表"), tx("词表"), "", func() {
		voiceColumn(c, func() {
			for i, term := range cfg.Vocabulary {
				ui.Row(c).Key("voice-term-" + term.Term + "\x00" + term.HeardAs).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, term.Term).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0)
					if term.HeardAs != "" {
						ui.Text(c, fmt.Sprintf(tx("常被听成「%s」"), term.HeardAs)).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").MinWidth(0)
					}
					if smallIconButton(c, pal, icClose, fmt.Sprintf(tx("移除 %s"), term.Term)).Clicked() {
						s.saveVoice(func(v *speech.Settings) { v.Vocabulary = slices.Delete(slices.Clone(v.Vocabulary), i, i+1) })
					}
				})
			}
			voiceLine(c, func() {
				a := textField(c, pal, &f.term, btnM, true).Label(tx("正确写法")).Placeholder(tx("正确写法")).Width(150)
				b := textField(c, pal, &f.heard, btnM, true).Label(tx("常被听成")).Placeholder(tx("常被听成（可不填）")).Width(170)
				add := usableButton(c, btnSecondary, tx("添加"), strings.TrimSpace(f.term) != "").Clicked()
				if a.Submitted() || b.Submitted() || add {
					s.addVoiceTerm()
				}
			})
			voiceProblem(c, f.termErr)
		})
	})
}

func (s *Shell) addVoiceTerm() {
	f := &s.voice.form
	f.termErr = ""
	term, ok := speech.NormalizeTerm(speech.Term{Term: f.term, HeardAs: f.heard})
	switch {
	case !ok:
		return
	case len(s.voice.cfg.Vocabulary) >= speech.MaxVocabularyEntries:
		f.termErr = fmt.Sprintf(tx("词表最多 %d 条，请先移除一些"), speech.MaxVocabularyEntries)
		return
	case slices.Contains(s.voice.cfg.Vocabulary, term):
		f.termErr = tx("词表里已经有这一条了")
		return
	}
	f.term, f.heard = "", ""
	s.saveVoice(func(v *speech.Settings) { v.Vocabulary = append(slices.Clone(v.Vocabulary), term) })
}

// voicePolishRow is AI cleanup: off until the user picks a service and agrees
// to send it the words; another service, or the same at another address,
// asks again.
func (s *Shell) voicePolishRow(c *ui.Context, pal *palette, cfg speech.Settings) {
	f := &s.voice.form
	ai := cfg.AICleanup
	prefBlock(c, pal, tx("AI 润色"), tx("AI 润色"), "", func() {
		voiceColumn(c, func() {
			if len(f.polish) == 0 {
				voiceText(c, tx("需要一个用 API 密钥的模型服务（ChatGPT 登录不能用于润色）。"))
				if button(c, btnSecondary, tx("去添加模型服务")).AlignSelf(ui.Start).Clicked() {
					s.prefs.tab = tabModel
				}
				if ai.Enabled && button(c, btnSecondary, tx("关闭 AI 润色")).AlignSelf(ui.Start).Clicked() {
					s.saveVoice(func(v *speech.Settings) { v.AICleanup.Enabled = false })
				}
				return
			}
			const none = "选择模型服务…"
			names, cur := []string{tx(none)}, tx(none)
			var picked *app.SpeechCleanupService
			for i := range f.polish {
				svc := &f.polish[i]
				name := svc.Label + "（" + svc.Host + "）"
				if slices.Contains(names, name) {
					name += fmt.Sprintf(" #%d", i+1)
				}
				names = append(names, name)
				if svc.CredentialID == f.polishPick {
					cur, picked = name, svc
				}
			}
			if ui.Select(c, &cur, names).Label(tx("润色用的模型服务")).Width(320).MaxWidthPercent(100).Changed() {
				f.polishPick, f.polishModel = "", ""
				if i := slices.Index(names, cur); i > 0 {
					f.polishPick = f.polish[i-1].CredentialID
				}
				return
			}
			agreed := ai.Enabled && picked != nil && picked.CredentialID == ai.CredentialID && picked.ServiceID == ai.ConsentedService
			if ai.Enabled && !agreed {
				voiceProblem(c, tx("现在不会润色：润色用的服务和你同意过的不一样，请重新确认或关闭。"))
			}
			if picked != nil {
				textField(c, pal, &f.polishModel, btnM, true).Label(tx("润色用的模型")).Placeholder(fmt.Sprintf(tx("模型，默认 %s"), picked.Model)).Width(320).MaxWidthPercent(100)
				textField(c, pal, &f.cue, btnM, true).Label(tx("口头改口词")).Placeholder(tx("不用改口词")).Width(150).AlignSelf(ui.Start).Tooltip(tx("说到这个词，就删掉前面说错的那段。"))
				areaField(c, pal, &f.guide, btnM, true).Label(tx("润色要求")).Placeholder(speech.DefaultCleanupInstructions).Lines(2, 6).WidthPercent(100)
			}
			next := speech.AICleanupConfig{Enabled: true, CredentialID: f.polishPick, Model: strings.TrimSpace(f.polishModel),
				CorrectionWord: strings.TrimSpace(f.cue), Instructions: strings.TrimSpace(f.guide)}
			if next.CorrectionWord == "" {
				next.CorrectionWord = "-"
			}
			if picked != nil {
				next.ConsentedService = picked.ServiceID
			}
			voiceLine(c, func() {
				switch {
				case picked != nil && !agreed:
					if button(c, btnPrimary, tx("同意并开启润色")).Clicked() {
						s.ask = &askBox{
							title:   tx("开启 AI 润色？"),
							body:    fmt.Sprintf(tx("会发送：转写出的文字、词表里的词、当前工作区的名字、上面的润色要求。\n不会发送：录音、对话内容和你的文件。\n发往：%s，费用算在这个服务的账户上。最多等 10 秒，没等到就用原文。"), picked.Host),
							ok:      tx("同意"),
							run:     func() { s.saveVoice(func(v *speech.Settings) { v.AICleanup = next }) },
							consent: true,
						}
					}
				case agreed:
					was := ai
					was.CorrectionWord = ai.EffectiveCorrectionWord()
					if was.CorrectionWord == "" {
						was.CorrectionWord = "-"
					}
					if usableButton(c, btnSecondary, tx("保存润色设置"), next != was).Clicked() && next != was {
						s.saveVoice(func(v *speech.Settings) { v.AICleanup = next })
					}
				}
				if ai.Enabled && button(c, btnSecondary, tx("关闭 AI 润色")).Clicked() {
					s.saveVoice(func(v *speech.Settings) { v.AICleanup.Enabled, v.AICleanup.ConsentedService = false, "" })
				}
			})
		})
	})
}
