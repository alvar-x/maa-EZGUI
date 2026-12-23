import test from 'node:test'
import assert from 'node:assert/strict'
import { uploadAPK } from '../src/core/apkUpload.ts'

test('local APK uses a raw file and reports upload completion separately from installation', async t => {
  const original = globalThis.XMLHttpRequest
  t.after(() => { globalThis.XMLHttpRequest = original })
  let request
  globalThis.XMLHttpRequest = class {
    upload = {}
    headers = {}
    constructor() { request = this }
    open(method, path) { this.method = method; this.path = path }
    setRequestHeader(key, value) { this.headers[key] = value }
    send(body) { this.body = body }
  }
  const file = { name: '方舟.APK', size: 4 * 1024 ** 3 }
  const progress = []
  const result = uploadAPK(file, event => progress.push(event))
  assert.equal(request.method, 'POST')
  assert.equal(request.path, '/api/v1/updates/apk/upload')
  assert.equal(request.body, file)
  assert.equal(request.headers['Content-Type'], 'application/octet-stream')
  assert.equal(decodeURIComponent(request.headers['X-APK-Filename']), file.name)
  request.upload.onprogress({ loaded: 1024 })
  request.upload.onload()
  assert.deepEqual(progress, [{ loaded: 1024, total: file.size }, { loaded: file.size, total: file.size }])
  request.status = 200
  request.response = { apk: { installedVersionCode: 42 }, maa: {} }
  request.onload()
  assert.equal(await result, request.response)

  const failed = uploadAPK(file, () => {})
  request.status = 400
  request.response = { error: 'APK 证书不匹配' }
  request.onload()
  await assert.rejects(failed, /证书不匹配/)
})

test('invalid or oversized APK fails before any upload', async () => {
  await assert.rejects(uploadAPK({ name: 'test.apk', size: 4 * 1024 ** 3 + 1 }), /4 GiB/)
  await assert.rejects(uploadAPK({ name: 'test.zip', size: 42 }), /apk/)
  await assert.rejects(uploadAPK({ name: 'test.apk', size: 0 }), /非空/)
})
