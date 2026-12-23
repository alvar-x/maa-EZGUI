import type { APKUploadProgress, UpdateStatusSnapshot } from './types'

const maxAPKBytes = 4 * 1024 ** 3

// Send the File directly so the browser can stream it and report bytes sent.
export async function uploadAPK(
  file: File,
  onProgress: (progress: APKUploadProgress) => void,
): Promise<UpdateStatusSnapshot> {
  if (!/^.+\.apk$/i.test(file.name) || !file.size) throw new Error('请选择非空的 .apk 文件')
  if (file.size > maxAPKBytes) throw new Error('APK 文件不能超过 4 GiB')

  return new Promise((resolve, reject) => {
    const request = new XMLHttpRequest()
    request.open('POST', '/api/v1/updates/apk/upload')
    request.responseType = 'json'
    request.setRequestHeader('Content-Type', 'application/octet-stream')
    request.setRequestHeader('X-APK-Filename', encodeURIComponent(file.name))
    request.upload.onprogress = ({ loaded }) => onProgress({ loaded, total: file.size })
    request.upload.onload = () => onProgress({ loaded: file.size, total: file.size })
    request.onerror = () => reject(new Error('上传连接中断，请检查网络和安装状态'))
    request.onabort = () => reject(new Error('上传已取消'))
    request.onload = () => {
      if (request.status === 200 && request.response?.apk && request.response?.maa) {
        resolve(request.response)
      } else if (request.status === 401) {
        reject(new Error('登录已过期，请重新登录'))
      } else {
        reject(new Error(request.response?.error || `APK 上传失败（HTTP ${request.status}）`))
      }
    }
    request.send(file)
  })
}
