// Single source for the desktop drawings and for the native implementation.
// Everything right of "=" is plain JSON. Units: DIP (96 dpi). rect = [x, y, width, height].
const DESKTOP_SPEC = {
  "colors": {"window":"#121212","card":"#191919","cardHover":"#232323","line":"#2A2A2A","lineStrong":"#3D3D3D","text":"#F5F5F5","muted":"#A1A1AA","dim":"#8B8B94","accent":"#D0FF00","accentHover":"#DCFF3D","accentPressed":"#B4DD00","onAccent":"#161A00","online":"#19D56E","warn":"#FFC069","danger":"#FF7B7B"},
  "fonts": {"ui":["Segoe UI Variable Text","Microsoft YaHei UI","Segoe UI"],"mono":["Cascadia Mono","Consolas"]},
  "windows": {
    "connect": {"title":"未连接","size":[420,600],"items":[
      {"t":"mark","rect":[178,92,64,64]},
      {"t":"text","rect":[24,184,372,34],"text":"连接这台电脑","size":24,"weight":600,"align":"center"},
      {"t":"text","rect":[48,226,324,44],"text":"让你自己的 AI 应用使用这台电脑的算力。","size":14,"color":"muted","align":"center"},
      {"t":"text","rect":[32,300,356,20],"text":"设备名称","size":13,"color":"muted"},
      {"t":"field","rect":[32,326,356,48],"text":"我的工作电脑","size":15},
      {"t":"button","rect":[32,398,356,48],"text":"开始连接","kind":"primary"},
      {"t":"button","rect":[32,540,172,36],"text":"使用说明","kind":"text"},
      {"t":"button","rect":[216,540,172,36],"text":"隐私说明","kind":"text"}]},
    "pairing": {"title":"等待授权","size":[420,600],"items":[
      {"t":"text","rect":[24,86,372,34],"text":"在网页中确认这台设备","size":24,"weight":600,"align":"center"},
      {"t":"text","rect":[40,130,340,22],"text":"打开网页后输入配对码，并核对设备名称","size":14,"color":"muted","align":"center"},
      {"t":"card","rect":[32,188,356,128],"radius":16},
      {"t":"text","rect":[32,216,356,48],"text":"KMPQR-7X4WZ","size":36,"weight":600,"align":"center","font":"mono","id":"code"},
      {"t":"text","rect":[32,274,356,20],"text":"剩余 04:32","size":14,"color":"muted","align":"center","id":"left"},
      {"t":"meter","rect":[32,332,356,3],"value":0.907},
      {"t":"button","rect":[32,368,356,48],"text":"复制配对码并打开网页","kind":"primary"},
      {"t":"button","rect":[32,428,356,40],"text":"取消配对","kind":"text"},
      {"t":"text","rect":[32,530,356,40],"text":"不要把配对码发给别人。\nAetherHub 不会向你索要它。","size":13,"color":"dim","align":"center"}]},
    "expired": {"title":"配对码过期","size":[420,600],"items":[
      {"t":"text","rect":[24,86,372,34],"text":"配对码已过期","size":24,"weight":600,"align":"center"},
      {"t":"text","rect":[40,130,340,22],"text":"旧码不能再用于授权，请重新获取","size":14,"color":"muted","align":"center"},
      {"t":"card","rect":[32,188,356,128],"radius":16},
      {"t":"text","rect":[32,216,356,48],"text":"KMPQR-7X4WZ","size":36,"weight":600,"align":"center","font":"mono","color":"dim","strike":true},
      {"t":"text","rect":[32,274,356,20],"text":"已失效","size":14,"color":"warn","align":"center"},
      {"t":"button","rect":[32,368,356,48],"text":"获取新配对码","kind":"primary"},
      {"t":"button","rect":[32,428,356,40],"text":"返回","kind":"text"}]},
    "connected": {"title":"已连接","size":[420,600],"settings":true,"items":[
      {"t":"text","rect":[24,86,372,34],"text":"我的工作电脑","size":24,"weight":600,"align":"center"},
      {"t":"status","rect":[24,128,372,22],"text":"在线，空闲","size":14,"color":"online"},
      {"t":"card","rect":[32,188,356,124],"radius":16},
      {"t":"text","rect":[52,206,316,20],"text":"设备环境","size":13,"color":"muted"},
      {"t":"text","rect":[52,232,316,24],"text":"NVIDIA 显卡已识别","size":15},
      {"t":"text","rect":[52,262,316,24],"text":"数字人运行环境已就绪","size":15},
      {"t":"text","rect":[32,336,356,24],"text":"没有正在运行的任务","size":14,"color":"muted","align":"center"},
      {"t":"button","rect":[32,376,356,48],"text":"暂停运行","kind":"secondary"},
      {"t":"button","rect":[32,436,356,40],"text":"打开控制台","kind":"text"}]},
    "setupWelcome": {"title":"安装 1 欢迎","size":[560,440],"step":1,"items":[
      {"t":"mark","rect":[40,88,52,52]},
      {"t":"text","rect":[40,164,480,40],"text":"安装 AetherHub","size":28,"weight":600},
      {"t":"text","rect":[40,212,440,48],"text":"把这台电脑连接到你的 AetherHub 账户。安装只对当前 Windows 用户生效，不需要管理员权限。","size":15,"color":"muted"},
      {"t":"text","rect":[40,300,480,20],"text":"AetherHub Desktop，Windows x64","size":13,"color":"dim"},
      {"t":"button","rect":[288,376,104,44],"text":"退出","kind":"secondary"},
      {"t":"button","rect":[404,376,116,44],"text":"下一步","kind":"primary"}]},
    "setupTerms": {"title":"安装 2 条款","size":[560,440],"step":2,"items":[
      {"t":"text","rect":[40,72,480,34],"text":"阅读安装条款","size":22,"weight":600},
      {"t":"card","rect":[40,120,480,176],"radius":12},
      {"t":"text","rect":[56,134,440,148],"text":"此处显示随安装包发布、已获批准的条款全文，可用滚轮和键盘滚动。\n\n条款版本与网页下载时确认的版本一致。版本不一致时不能继续安装。","size":14,"color":"muted"},
      {"t":"check","rect":[40,312,480,24],"text":"我已阅读并同意以上条款","size":14},
      {"t":"button","rect":[288,376,104,44],"text":"上一步","kind":"secondary"},
      {"t":"button","rect":[404,376,116,44],"text":"安装","kind":"primary"}]},
    "setupProgress": {"title":"安装 3 进度","size":[560,440],"step":3,"items":[
      {"t":"text","rect":[40,128,480,34],"text":"正在安装","size":22,"weight":600},
      {"t":"text","rect":[40,170,480,24],"text":"正在核对文件完整性","size":15,"color":"muted"},
      {"t":"meter","rect":[40,216,480,6],"value":0.45},
      {"t":"text","rect":[40,234,480,20],"text":"请不要关闭电脑","size":13,"color":"dim"},
      {"t":"button","rect":[416,376,104,44],"text":"取消","kind":"secondary"}]},
    "setupDone": {"title":"安装 4 完成","size":[560,440],"step":4,"items":[
      {"t":"mark","rect":[40,88,52,52]},
      {"t":"text","rect":[40,164,480,40],"text":"安装完成","size":28,"weight":600},
      {"t":"text","rect":[40,212,440,48],"text":"打开 AetherHub 获取配对码，然后在网页中确认这台设备。","size":15,"color":"muted"},
      {"t":"button","rect":[264,376,104,44],"text":"关闭","kind":"secondary"},
      {"t":"button","rect":[380,376,140,44],"text":"打开客户端","kind":"primary"}]}
  }
};
if (typeof module === 'object') module.exports = DESKTOP_SPEC;
