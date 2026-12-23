import type { Message, PlaygroundAttachment } from '../../types'
import { getMessageContent } from '../message/message-utils'

// This only offers a tool. The model still has to request it before any image charge.
const visual =
  /生成.{0,18}[图圖照]|来一张|來一張|做一张|做一張|图片|圖片|图像|圖像|图标|圖標|图案|圖案|插图|插圖|出图|出圖|张图|張圖|生图|生圖|画|畫|照片|攝影|摄影|海报|海報|头像|頭像|壁纸|壁紙|封面|插绘|插繪|绘制|繪製|描いて|描く|絵|画像|イラスト|写真|ポスター|ロゴ|\b(?:draw|paint|sketch|illustrate|render|image|photo|portrait|picture|artwork|illustration|poster|wallpaper|logo|avatar|icon|photograph|banner|sticker|comic|art|watercolou?r)s?\b/i
const change =
  /编辑|編輯|修改|改成|改为|改為|改一下|换|換|调亮|調亮|调整|調整|去掉|删除|刪除|變|变|加个|加個|添加|加上|加一|移除|滤镜|濾鏡|背景|裁剪|修复|修復|上色|换色|美化|扩图|擴圖|变成|色に|して|変え|消して|編集|\b(?:edit|adjust|change|remove|turn|make|replace|add|recolo[u]?r|crop|retouch|transform|put|give|erase|brighten|darken|convert|swap|use)\b/i
const fresh =
  /另[一外]|全新|重新[画畫]|新[图圖]|新的[图圖]|生成一|[画畫]一|新しい|\b(?:new|another|from scratch|unrelated)\b/i
const followUp =
  /色|加点|加點|戴个|戴個|让它|讓它|让他|让她|穿上|换上|改下|改成|再来|再來|更亮|更暗|大点|小点|风格|風格|水彩|卡通|写实|寫實|戴上|模糊|清晰|去除|抠|摳|放大|缩小|縮小|再给|再給|重做|重新|做成|亮一点|暗一点|\b(?:red|green|blue|black|white|brighter|darker|smaller|bigger|again|more|less|style|instead|now)\b/i
const textOnly =
  /代码|代碼|源码|源碼|提示词|提示詞|教程|不要[生成画圖图]|不要[畫绘]|怎么|怎麼|如何|コード|プロンプト|方法|\b(?:svg|html|css|prompt|code|tutorial|explain|how to|do not|don't)\b/i

export function imageTurn(
  messages: Message[],
  attachment?: PlaygroundAttachment
) {
  const current = messages.at(-2)
  if (current?.from !== 'user' || attachment?.kind === 'text') return
  const prompt = getMessageContent(current).trim()
  if (!prompt || textOnly.test(prompt) || prompt.length > 8000) return
  const previous = messages
    .slice(0, -2)
    .filter((m) => m.status !== 'error' && m.from !== 'system')
  const last = [...previous]
    .reverse()
    .find((m) => m.from === 'assistant' && m.imageId)
  const edit = change.test(prompt)
  if (
    attachment &&
    (!edit ||
      /什么|什麼|分析|识别|識別|描述|解释|解釋|what|describe|identify|analyze|教えて|何色/i.test(
        prompt
      ))
  ) {
    return
  }
  if (
    !visual.test(prompt) &&
    !attachment &&
    !(last && (edit || (previous.at(-1) === last && followUp.test(prompt))))
  ) {
    return
  }
  const reference =
    !attachment &&
    last &&
    (!fresh.test(prompt) || /这张|這張|原图|原圖|this image/i.test(prompt))
      ? last
      : undefined
  const history = previous
    .slice(-12)
    .map((m) => ({
      role: m.from,
      content: (m.imageId ? '[Image created]' : getMessageContent(m)).slice(
        0,
        1800
      ),
    }))
    .filter((m) => m.content)
  return { prompt, history, reference }
}
