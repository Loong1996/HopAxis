import {strict as assert} from 'node:assert'
import {APIError, Client} from '../typescript/hopaxis.ts'

const origin = process.env.SDK_ORIGIN!
const reader = new Client(origin, process.env.SDK_READ!)
const writer = new Client(origin, process.env.SDK_WRITE!)
assert.throws(() => new Client('http://localhost', 'key'))
assert.throws(() => reader.endpoints('..'))
const state = await reader.state()
await assert.rejects(reader.preview(state.revision, state.catalog), e => e instanceof APIError && e.status === 403)
const p = await writer.preview(state.revision, state.catalog)
const job = await writer.apply(p.id)
assert.equal((await reader.job(job.id)).status, 'succeeded')
assert.equal((await writer.apply(p.id)).revision, job.revision)
assert.deepEqual((await reader.endpoints('app')).endpoints, [{entry:'edge', endpoint:process.env.SDK_ENTRY}])
