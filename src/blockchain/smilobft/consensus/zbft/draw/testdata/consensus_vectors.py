#!/usr/bin/env python3
"""An independent implementation, in plain Python with the Keccak-256 of crosscheck.py, of the functions of the consensus which choose
and seed: draw.ticketOf and draw.Select, staking.GenesisSeed, FallbackSeed, seedWith and RevealInput, core.lotteryAlpha and
lotteryWins. The vectors pinned in the Go tests (draw/tickets_test.go TestTicketVectors, staking/seed_vectors_test.go,
core/lottery_vectors_test.go) are the output of this script, not of the Go code, so a platform which computes another value
(an integer width, a byte order) fails them.
usage: python3 -I consensus_vectors.py"""
import os, struct, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from crosscheck import keccak256  # noqa: E402


def u256(v):            # common.BigToHash / hashOfU64: 32 bytes big endian
    return v.to_bytes(32, 'big')


def ticket_of(seed, key):
    return keccak256(b'zbft/ticket/1' + seed + key)


def select(seed, keys, m):
    order = sorted(range(len(keys)), key=lambda i: (ticket_of(seed, keys[i]), keys[i]))
    return order[:min(m, len(keys))]


def genesis_seed(chain_id):
    return keccak256(b'ZBFT-GENESIS-SEED' + u256(chain_id))


def fallback_seed(prev, epoch):
    return keccak256(b'ZBFT-SEED-FALLBACK' + prev + u256(epoch))


def seed_with(prev, epoch, reveals, indexes):
    if not reveals:
        return fallback_seed(prev, epoch)
    buf = b'ZBFT-SEED-v2' + prev + u256(epoch)
    for r, i in zip(reveals, indexes):
        buf += u256(i) + r
    return keccak256(buf)


def reveal_input(chain_id, epoch, seed):
    return keccak256(b'ZBFT-REVEAL-v1' + u256(chain_id) + u256(epoch) + seed)


def lottery_alpha(parent, height, rnd):
    return keccak256(b'ZBFT-LOTTERY/1' + parent + struct.pack('>QQ', height, rnd & ((1 << 64) - 1)))


def threshold(n, winners):
    return ((1 << 256) * winners) // n


def wins(beta, n, winners):
    if n <= 0:
        return False
    if winners >= n:
        return True
    return int.from_bytes(beta, 'big') < threshold(n, winners)


if __name__ == '__main__':
    assert fallback_seed(genesis_seed(1), 0) != genesis_seed(1)
    seed = keccak256(b'vector seed')
    keys = [b'key-%d' % i for i in range(6)]
    print('seed', seed.hex())
    for k in keys:
        print('ticket', k.decode(), ticket_of(seed, k).hex())
    print('select3', select(seed, keys, 3), 'select9', select(seed, keys, 9))
    for cid in (0, 1, 1337, 2 ** 64 + 5):
        print('genesis', cid, genesis_seed(cid).hex())
    g = genesis_seed(1337)
    for e in (0, 7, 2 ** 40):
        print('fallback', e, fallback_seed(g, e).hex())
    r = [keccak256(b'reveal-%d' % i) for i in range(3)]
    print('reveals', ' '.join(x.hex() for x in r))
    print('seedwith none', seed_with(g, 3, [], []).hex())
    print('seedwith 0,2', seed_with(g, 3, [r[0], r[2]], [0, 2]).hex())
    print('seedwith 2,0', seed_with(g, 3, [r[2], r[0]], [2, 0]).hex())
    print('seedwith 1,4,9', seed_with(g, 11, r, [1, 4, 9]).hex())
    for cid, e in ((1337, 0), (1337, 5), (1, 5)):
        print('reveal', cid, e, reveal_input(cid, e, seed).hex())
    parent = keccak256(b'parent block')
    print('parent', parent.hex())
    for h, rd in ((1, 0), (1, 1), (123456789, 0), (2 ** 40, 7), (5, -1)):
        print('alpha', h, rd, lottery_alpha(parent, h, rd).hex())
    for n, w in ((7, 3), (100, 24), (3, 1), (1000, 1), (1 << 10, 3)):
        t = threshold(n, w)
        print('threshold', n, w, hex(t), 'below:', wins(u256(t - 1), n, w), 'at:', wins(u256(t), n, w), 'above:', wins(u256(t + 1), n, w))
    print('winners>=n', wins(b'\xff' * 32, 4, 4), wins(b'\xff' * 32, 4, 9), 'n=0', wins(b'', 0, 1))
