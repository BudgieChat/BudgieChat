// Boils down the browser's getStats for the server's log. Counters come as what happened
// since the last call. PROTOCOL.md "Calls" says what each one means.

type Stat = Record<string, any>
export type Totals = Record<string, number>
export type Stats = Record<string, number | string>

const round = (n: number, digits = 0) => Number(n.toFixed(digits))

export function readStats(
  report: { forEach(f: (s: Stat) => void): void },
  prev: Totals,
  seconds = STATS_SECONDS,
): { stats: Stats; totals: Totals } {
  const totals: Totals = {}
  const stats: Stats = {}
  const add = (key: string, n: unknown) => {
    if (typeof n === 'number') totals[key] = (totals[key] ?? 0) + n
  }
  const since = (key: string) => Math.max(0, (totals[key] ?? 0) - (prev[key] ?? 0))
  const set = (key: string, n: unknown, times = 1, digits = 0) => {
    if (typeof n === 'number' && Number.isFinite(n)) stats[key] = round(n * times, digits)
  }
  const byId = new Map<string, Stat>()
  let pairId: string | undefined
  let jitter = -1

  report.forEach((s) => {
    byId.set(s.id, s)
    const video = s.kind === 'video'

    switch (s.type) {
      case 'transport':
        pairId = s.selectedCandidatePairId ?? pairId
        break
      case 'inbound-rtp':
        if (video) {
          add('v_pkts', s.packetsReceived)
          add('v_lost', s.packetsLost)
          add('v_frames', s.framesDecoded)
          add('v_dropped', s.framesDropped)
          add('v_freezes', s.freezeCount)
          add('v_freeze_s', s.totalFreezesDuration)
          add('v_bytes', s.bytesReceived)
          add('v_nack', s.nackCount)
          add('v_pli', s.pliCount)
          set('v_fps', s.framesPerSecond)
          set('v_w', s.frameWidth)
        } else {
          add('in_pkts', s.packetsReceived)
          add('in_lost', s.packetsLost)
          add('in_concealed', s.concealedSamples)
          add('in_silent', s.silentConcealedSamples)
          add('in_samples', s.totalSamplesReceived)
          add('in_delay', s.jitterBufferDelay)
          add('in_emitted', s.jitterBufferEmittedCount)

          if (typeof s.jitter === 'number') jitter = Math.max(jitter, s.jitter)
        }

        break
      case 'outbound-rtp':
        if (video) {
          add('s_bytes', s.bytesSent)
          add('s_retrans', s.retransmittedPacketsSent)
          add('s_nack', s.nackCount)
          add('s_pli', s.pliCount)
          set('s_fps', s.framesPerSecond)
          set('s_w', s.frameWidth)

          if (s.qualityLimitationReason && s.qualityLimitationReason !== 'none') {
            stats.s_quality = s.qualityLimitationReason
          }
        } else {
          add('mic_pkts', s.packetsSent)
        }

        break
      case 'remote-inbound-rtp':
        if (!video) {
          set('up_loss_pct', s.fractionLost, 100, 1)
          set('up_jitter_ms', s.jitter, 1000)
          set('up_rtt_ms', s.roundTripTime, 1000)
        }

        break
      case 'media-source':
        if (!video) {
          add('mic_energy', s.totalAudioEnergy)
          add('mic_seconds', s.totalSamplesDuration)
          set('erl', s.echoReturnLoss, 1, 1)
          set('erle', s.echoReturnLossEnhancement, 1, 1)
        }

        break
    }
  })

  const pair = pairId ? byId.get(pairId) : undefined
  const local = pair ? byId.get(pair.localCandidateId) : undefined

  if (local?.protocol) stats.net = local.protocol

  if (local?.candidateType) stats.cand = local.candidateType

  set('rtt_ms', pair?.currentRoundTripTime, 1000)
  set('out_kbps', pair?.availableOutgoingBitrate, 1 / 1000)

  for (const key of ['mic_pkts', 'in_pkts', 'in_lost', 'v_pkts', 'v_lost']) {
    if (key in totals) stats[key] = since(key)
  }

  for (const key of ['v_frames', 'v_dropped', 'v_freezes', 'v_nack', 'v_pli']) {
    if (key in totals) stats[key] = since(key)
  }

  for (const key of ['s_retrans', 's_nack', 's_pli']) {
    if (key in totals) stats[key] = since(key)
  }

  if (jitter >= 0) set('in_jitter_ms', jitter, 1000)

  // a slot nobody talks on makes up silence all the time, and nobody hears that
  const heard = since('in_samples') - since('in_silent')

  if (heard > 0)
    set('conceal_pct', ((since('in_concealed') - since('in_silent')) / heard) * 100, 1, 1)

  if (since('in_emitted') > 0) set('buffer_ms', (since('in_delay') / since('in_emitted')) * 1000)

  if (since('mic_seconds') > 0) {
    set('mic_level', Math.sqrt(since('mic_energy') / since('mic_seconds')), 1, 3)
  }

  if ('v_freeze_s' in totals) set('v_freeze_ms', since('v_freeze_s'), 1000)

  if ('v_bytes' in totals) set('v_kbps', (since('v_bytes') * 8) / 1000 / seconds)

  if ('s_bytes' in totals) set('s_kbps', (since('s_bytes') * 8) / 1000 / seconds)

  // the screen's numbers mean nothing while no screen runs; they keep their last values
  const drop = (prefix: string) => {
    for (const key of Object.keys(stats)) if (key.startsWith(prefix)) delete stats[key]
  }

  if (!since('v_pkts')) drop('v_')

  if (!since('s_bytes')) {
    drop('s_')
    delete stats.out_kbps
  }

  return { stats, totals }
}

export const STATS_SECONDS = 10
