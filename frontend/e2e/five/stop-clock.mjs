import {createRequire} from 'node:module'
import http from 'node:http'

const requireFrontend=createRequire(new URL('../../package.json',import.meta.url))

export async function watchBrowserStops(target,clock,received) {
  const proxy=requireFrontend('http-proxy').createProxyServer({target})
  const sockets=new Set()
  const browser=http.createServer((request,response)=>proxy.web(request,response))
  browser.on('connection',socket=>{
    sockets.add(socket)
    socket.once('close',()=>sockets.delete(socket))
  })
  proxy.on('error',(error,_request,connection)=>{
    if (connection instanceof http.ServerResponse && !connection.headersSent) {
      connection.writeHead(502).end('Unable to reach the isolated acceptance service')
    } else connection.destroy(error)
  })
  browser.on('upgrade',(request,socket,head)=>{
    if(new URL(request.url,target).pathname==='/api/ws') {
      const observe=correctFrames(clock,received)
      if(head.length) observe(head)
      socket.prependListener('data',observe)
    }
    proxy.ws(request,socket,head)
  })
  await new Promise((resolve,reject)=>browser.once('error',reject).listen(0,'127.0.0.1',resolve))
  return {
    url:'http://127.0.0.1:'+browser.address().port,
    close:()=>new Promise(resolve=>{
      browser.close(resolve)
      for(const socket of sockets) socket.destroy()
    })
  }
}

// Only observe Chrome's normal masked text messages. Proxy forwarding is unchanged.
function correctFrames(clock,received) {
  let remaining=Buffer.alloc(0)
  let watch=true
  return chunk=>{
    if(!watch) return
    const arrivedAt=clock()
    remaining=Buffer.concat([remaining,chunk])
    while(remaining.length>=2) {
      const text=remaining[0]===0x81
      if(!(remaining[1]&0x80)) { watch=false; return }
      const size=remaining[1]&0x7f
      const header=size===126?4:size===127?10:2
      if(remaining.length<header) return
      const length=size===126?remaining.readUInt16BE(2):size===127?Number(remaining.readBigUInt64BE(2)):size
      if(length>65536) { watch=false; return }
      const end=header+4+length
      if(remaining.length<end) return
      if(text) {
        const body=Buffer.from(remaining.subarray(header+4,end))
        for(let index=0;index<body.length;index++) body[index]^=remaining[header+(index%4)]
        try {
          const envelope=JSON.parse(body.toString('utf8'))
          if(envelope.type==='correct' && envelope.data?.sessionId && envelope.data?.messageId) {
            received({sessionId:envelope.data.sessionId,messageId:envelope.data.messageId,at:arrivedAt})
          }
        } catch { /* The product's non-JSON frames are outside this measurement. */ }
      }
      remaining=remaining.subarray(end)
    }
  }
}
