package mlow

import "github.com/rs/zerolog"

// MLow top-level decoder: RED strip → TOC routing → active-frame decode (3 chained
// 20 ms internal frames: LSF → pulses → pitch/gains → reconstruct → CELP synthesis)
// → per-packet harmonic postfilter → 60 ms PCM. Cross-frame predictor and synthesis
// history persist across calls (the stream is continuous).
//
// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L1-L218

const (
	opusFrameSamps = 960  // 60 ms @ 16 kHz
	maxPacketSamps = 1920 // 120 ms, the most one packet may carry
)

// SmplDecoderState is the cross-frame decoder state: LSF predictor, previous NLSF,
// the CELP synthesis state, and the harmonic-postfilter state.
type SmplDecoderState struct {
	Lstate   SmplLsfState
	PrevNLSF []float32
	Celp     *CelpDecState
	Harm     *HarmPostfilterState
}

func newSmplDecoderState() *SmplDecoderState {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/smpl_synth.rs#L641-L672
	return &SmplDecoderState{Celp: NewCelpDecState(), Harm: NewHarmPostfilterState()}
}

// snapshot copies what decoding a frame body advances; the postfilter runs only after
// the body is known to be good.
func (s *SmplDecoderState) snapshot() SmplDecoderState {
	celp := *s.Celp
	celp.acbState = append([]float32(nil), s.Celp.acbState...)
	celp.hp.xOld = append([]float32(nil), s.Celp.hp.xOld...)
	return SmplDecoderState{Lstate: s.Lstate, PrevNLSF: append([]float32(nil), s.PrevNLSF...), Celp: &celp}
}

func (s *SmplDecoderState) restore(b SmplDecoderState) {
	s.Lstate, s.PrevNLSF, s.Celp = b.Lstate, b.PrevNLSF, b.Celp
}

// MlowDecoder is a stateful pure-Go MLow decoder.
type MlowDecoder struct {
	state              *SmplDecoderState
	redundancy         int32
	droppedUnsupported uint32
	malformed          uint32
	log                zerolog.Logger
}

// NewMlowDecoder allocates a fresh decoder.
func NewMlowDecoder(opts ...Option) *MlowDecoder {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L36-L41
	return &MlowDecoder{state: newSmplDecoderState(), log: resolveConfig(opts).log}
}

// SetRedundancy sets the negotiated RED redundancy level (0 = bare frames).
func (d *MlowDecoder) SetRedundancy(n int) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L44-L46
	d.redundancy = int32(n)
}

// Reset clears the cross-frame state (call at a stream discontinuity).
func (d *MlowDecoder) Reset() {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L49-L51
	d.state = newSmplDecoderState()
}

// Decode decodes one RTP MLow payload into a 60 ms (960-sample) PCM frame, float in [-1, 1].
func (d *MlowDecoder) Decode(payload []byte) []float32 {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L54-L72
	if len(payload) == 0 {
		d.log.Trace().Msg("decode: empty payload, emitting silence")
		return make([]float32, opusFrameSamps)
	}
	d.log.Trace().Int("payload_bytes", len(payload)).Int32("redundancy", d.redundancy).Msg("decode packet")
	if d.redundancy > 0 {
		frames, err := DepackSplitRed(payload, d.log)
		if err != nil {
			d.log.Debug().Err(err).Int("payload_bytes", len(payload)).Msg("decode: RED depack failed, emitting silence")
			return make([]float32, opusFrameSamps)
		}
		var main []byte
		if len(frames) > 0 {
			main = frames[len(frames)-1].Data // the main (current) frame is last
		}
		d.log.Trace().Int("red_frames", len(frames)).Int("main_bytes", len(main)).Msg("decode: RED depacked")
		return d.decodeBare(main)
	}
	return d.decodeBare(payload)
}

// decodeBare routes a payload that is either one MLow frame or a multiframe envelope.
// The envelope goes first: under the TOC grammar its first byte reads as a SID.
func (d *MlowDecoder) decodeBare(payload []byte) []float32 {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/61e6064/wacore/src/voip/mlow/decoder.rs#L205-L275
	if !isMultiframe(payload) {
		return d.decodeFrame(payload)
	}
	frames, ok := splitMultiframe(payload)
	declared := 0
	for _, f := range frames {
		declared += silenceSamples(ParseSmplTOC(f[0]).FrameMs)
	}
	if !ok || declared > maxPacketSamps {
		d.conceal(payload, "multiframe envelope")
		return make([]float32, opusFrameSamps)
	}
	out := make([]float32, 0, declared)
	for _, f := range frames {
		out = append(out, d.decodeFrame(f)...)
	}
	return out
}

func (d *MlowDecoder) conceal(frame []byte, what string) {
	d.malformed++
	if d.malformed == 1 || d.malformed%100 == 0 {
		d.log.Warn().Uint32("concealed", d.malformed).Uint8("toc_byte", frame[0]).
			Int("frame_bytes", len(frame)).Str("what", what).Msg("concealing malformed MLow frame")
	}
}

// silenceSamples is what a frame without audio occupies: its own duration at 16 kHz.
func silenceSamples(frameMs int) int {
	return min(max(16*frameMs, 1), maxPacketSamps)
}

func (d *MlowDecoder) decodeFrame(frame []byte) []float32 {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L74-L99
	if len(frame) == 0 {
		d.log.Trace().Msg("decode frame: empty, emitting silence")
		return make([]float32, opusFrameSamps)
	}
	toc := ParseSmplTOC(frame[0], d.log)
	outLen := silenceSamples(toc.FrameMs)
	d.log.Trace().Int("frame_bytes", len(frame)).Uint8("toc_byte", frame[0]).
		Bool("std_opus", toc.StdOpus).Bool("sid", toc.SID).Bool("active", toc.Active).
		Bool("voiced", toc.Voiced).Int("frame_ms", toc.FrameMs).Int("sample_rate", toc.SampleRate).
		Int("out_len", outLen).Msg("decode frame")
	if toc.StdOpus {
		d.log.Debug().Msg("decode frame: standard-Opus packet, not handled, emitting silence")
		return make([]float32, outLen)
	}
	// SID carries comfort noise the original plays at about -72 dB; here it is silence. An
	// inactive frame carries sound (quiet speech, background) and the original decodes it;
	// muting it cuts speech and desyncs the next frame.
	if toc.SID {
		d.log.Trace().Msg("decode frame: SID, emitting silence")
		return make([]float32, outLen)
	}
	// TOC only, no body: DTX silence.
	if len(frame) == 1 {
		return make([]float32, outLen)
	}
	if toc.SampleRate != 16000 || toc.FrameMs <= 10 {
		d.droppedUnsupported++
		if d.droppedUnsupported == 1 || d.droppedUnsupported%100 == 0 {
			d.log.Warn().
				Uint32("dropped", d.droppedUnsupported).
				Uint8("toc_byte", frame[0]).
				Int("sample_rate", toc.SampleRate).
				Bool("low_rate", toc.Flag2).
				Int("frame_ms", toc.FrameMs).
				Msg("dropping unsupported active MLow frame")
		}
		return make([]float32, outLen)
	}
	return d.decodeCodedFrame(frame, outLen, (toc.FrameMs+10)/20, toc.Active)
}

func (d *MlowDecoder) decodeCodedFrame(frame []byte, outLen, frames int, codedActive bool) []float32 {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/61e6064/wacore/src/voip/mlow/decoder.rs#L345-L558
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/ed12f359a086b28e807ba236f0977af1000859fe/wacore/src/voip/mlow/decoder.rs#L101-L217
	config := int(frame[0]>>2) & 1
	tbl := LoadSmplTables()
	synthT := LoadSmplSynthTables()
	mem := LoadSmplMem()
	dec := NewRangeDecoder(frame[1:])
	lowRate := (frame[0]>>2)&1 != 0
	numSubframes := int32(4)
	if lowRate {
		numSubframes = 2
	}

	d.log.Trace().Int("config", config).Bool("low_rate", lowRate).Int("body_bytes", len(frame)-1).Int("internal_frames", frames).Msg("decode active frame")

	before := d.state.snapshot()
	pulseClass := int32(0)
	if codedActive {
		pulseClass = 1
	}
	out := make([]float32, 0, frames*SmplIntfLen)
	packetLags := make([]float32, 0, frames*8)
	var avgNormBr float32
	for f := 0; f < frames; f++ {
		lsf := DecodeSmplLsf(dec, tbl, &d.state.Lstate, config, f, codedActive)
		pulses := DecodeSmplPulses(dec, mem, SmplIntfLen, numSubframes, pulseClass, int32(config), lsf.Stage1)
		voiced := lsf.Stage1 == 1
		var total int32
		for _, c := range pulses.Subfr {
			total += c
		}
		params := CelpDecParams{Voiced: voiced, SfPulses: pulses.Subfr, TotalPulses: total}
		if voiced {
			pr := DecodeSmplPitch(dec, mem, &d.state.Lstate, SmplIntfLen, numSubframes, int32(config), pulses.Subfr)
			for b := 0; b < 8; b++ {
				v := float64(pr.BlockLags[b])*0.5 + 32.0
				if v > 320.0 {
					v = 320.0
				}
				params.BlockLags[b] = float32(v)
			}
			for sf := 0; sf < int(numSubframes); sf++ {
				params.AcbgIdx[sf] = pr.GainIdx[sf]
				if pr.FiltIdx[sf] > 0 {
					params.FcbgIdx[sf] = pr.FiltIdx[sf]
				}
			}
		} else {
			g := DecodeSmplGains(dec, mem, numSubframes, pulses.Subfr)
			params.NrgresDbqQ14 = g.GainQ
			params.FcbgIdx = g.NrgRes
		}
		packetLags = append(packetLags, params.BlockLags[:]...)
		avgNormBr += SmplGetNormalizedBitrate(params.TotalPulses, SmplIntfLen)

		d.log.Trace().Int("intf", f).Bool("voiced", voiced).Int32("stage1", lsf.Stage1).
			Int32("grid", lsf.Grid).Int32("total_pulses", total).Int("nlsf_len", len(d.state.PrevNLSF)).
			Msg("decode internal frame params")

		nlsf := SmplReconstructNLSF(synthT, int(lsf.Stage1), config, int(lsf.Grid), &lsf.Stage2, d.state.PrevNLSF)
		var sig [SmplIntfLen]float32
		d.state.Celp.SynthFrame(nlsf, int(lsf.Extra), pulses.Pulses, &params, lowRate, SmplIntfLen, sig[:])
		d.state.PrevNLSF = nlsf
		out = append(out, sig[:]...)
	}
	// The range decoder reads zeros past the end without flagging an error; comparing where
	// it stopped with the body length is what exposes a corrupt frame.
	consumed := (max(int(dec.Tell()), 0) + 7) / 8
	if body := len(frame) - 1; dec.Err != 0 || consumed < body || consumed > body+4 {
		d.state.restore(before)
		d.conceal(frame, "frame body")
		return make([]float32, outLen)
	}

	// Per-packet harmonic postfilter (final pitch comb + 48-sample group delay) over the whole packet.
	plen := len(out)
	d.log.Trace().Int("samples", plen).Int("packet_lags", len(packetLags)).Msg("decode active frame: applying harmonic postfilter")
	SmplHarmPostfilter(d.state.Harm, out, plen, packetLags, len(packetLags), avgNormBr/float32(frames))

	pcm := make([]float32, len(out))
	for i, v := range out {
		switch {
		case v > 1.0:
			v = 1.0
		case v < -1.0:
			v = -1.0
		}
		pcm[i] = v
	}
	if outLen > 0 && outLen != len(pcm) {
		if outLen <= len(pcm) {
			pcm = pcm[:outLen]
		} else {
			np := make([]float32, outLen)
			copy(np, pcm)
			pcm = np
		}
	}
	return pcm
}
