import { describe, expect, it } from 'vitest'
import { readStats } from '../../src/core/call-stats'

const report = (over: Record<string, number> = {}) =>
  new Map<string, Record<string, unknown>>(
    [
      { id: 't', type: 'transport', selectedCandidatePairId: 'p' },
      {
        id: 'p',
        type: 'candidate-pair',
        localCandidateId: 'l',
        currentRoundTripTime: 0.042,
        availableOutgoingBitrate: 1_500_000,
      },
      { id: 'l', type: 'local-candidate', protocol: 'udp', candidateType: 'srflx' },
      {
        id: 'a1',
        type: 'inbound-rtp',
        kind: 'audio',
        packetsReceived: over.a1 ?? 100,
        packetsLost: over.lost ?? 1,
        jitter: 0.005,
        concealedSamples: over.concealed ?? 0,
        totalSamplesReceived: over.samples ?? 0,
        silentConcealedSamples: over.silent ?? 0,
        jitterBufferDelay: over.delay ?? 0,
        jitterBufferEmittedCount: over.emitted ?? 0,
      },
      {
        id: 'a2',
        type: 'inbound-rtp',
        kind: 'audio',
        packetsReceived: 50,
        packetsLost: 0,
        jitter: 0.02,
      },
      {
        id: 'v',
        type: 'inbound-rtp',
        kind: 'video',
        packetsReceived: over.vpkts ?? 10,
        packetsLost: 0,
        framesDecoded: 5,
        framesPerSecond: 5,
        frameWidth: 1920,
        freezeCount: 1,
        totalFreezesDuration: over.frozen ?? 0,
        bytesReceived: over.bytes ?? 0,
      },
      { id: 'o', type: 'outbound-rtp', kind: 'audio', packetsSent: over.sent ?? 500 },
      { id: 's', type: 'outbound-rtp', kind: 'video', bytesSent: over.sentBytes ?? 1000 },
      {
        id: 'r',
        type: 'remote-inbound-rtp',
        kind: 'audio',
        fractionLost: 0.025,
        roundTripTime: 0.05,
      },
      {
        id: 'm',
        type: 'media-source',
        kind: 'audio',
        totalAudioEnergy: over.energy ?? 0.04,
        totalSamplesDuration: over.heard ?? 4,
        echoReturnLoss: 12.34,
        echoReturnLossEnhancement: 30,
      },
    ].map((s) => [s.id as string, s]),
  )

describe('readStats', () => {
  it('finds the connection in use and puts numbers in simple units', () => {
    const { stats } = readStats(report(), {})

    expect(stats).toMatchObject({
      net: 'udp',
      cand: 'srflx',
      rtt_ms: 42,
      out_kbps: 1500,
      up_loss_pct: 2.5,
      up_rtt_ms: 50,
      mic_level: 0.1,
      erl: 12.3,
      erle: 30,
      in_jitter_ms: 20,
      v_fps: 5,
      v_w: 1920,
    })
  })

  it('adds up the voices and counts since the last call', () => {
    const first = readStats(report(), {})

    expect(first.stats.in_pkts).toBe(150)
    const next = readStats(
      report({
        a1: 300,
        lost: 11,
        sent: 1000,
        concealed: 960,
        silent: 480,
        samples: 5280,
        delay: 2,
        emitted: 100,
        vpkts: 20,
        frozen: 0.5,
        bytes: 12_500,
        sentBytes: 1000 + 12_500,
      }),
      first.totals,
    )

    expect(next.stats).toMatchObject({
      in_pkts: 200,
      in_lost: 10,
      mic_pkts: 500,
      conceal_pct: 10,
      buffer_ms: 20,
      v_freeze_ms: 500,
      v_kbps: 10,
      s_kbps: 10,
    })
    const longer = readStats(report({ vpkts: 20, bytes: 12_500 }), first.totals, 20)

    expect(longer.stats.v_kbps).toBe(5)
  })

  it('leaves out a screen that does not run', () => {
    const first = readStats(report(), {})
    const { stats } = readStats(report(), first.totals)

    expect(Object.keys(stats).filter((k) => k.startsWith('s_') || k.startsWith('v_'))).toEqual([])
    expect(stats.out_kbps).toBeUndefined()
    expect(stats.rtt_ms).toBe(42)
  })

  it('a browser without some of it gives what it has', () => {
    const { stats } = readStats(
      new Map([
        [
          'x',
          {
            id: 'x',
            type: 'outbound-rtp',
            kind: 'video',
            bytesSent: 1250,
            framesPerSecond: 5,
            qualityLimitationReason: 'bandwidth',
          },
        ],
      ]),
      {},
    )

    expect(stats).toEqual({ s_fps: 5, s_quality: 'bandwidth', s_kbps: 1 })
  })
})
