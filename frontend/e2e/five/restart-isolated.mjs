// The parent owns the temporary data directory and binary. No HTTP test routes are installed.
export function restartIsolatedProduct(){
  if(!process.send) throw Error('Run this scenario with the isolated browser runner')
  return new Promise((resolve,reject)=>{
    function complete(message){
      if(message?.type!=='restart-isolated-result')return
      clearTimeout(timer)
      process.off('message',complete)
      if(message.error)reject(Error(message.error))
      else resolve(message.observation)
    }
    const timer=setTimeout(()=>{
      process.off('message',complete)
      reject(Error('Isolated product did not become ready after restart'))
    },30000)
    process.on('message',complete)
    process.send({type:'restart-isolated-product'})
  })
}
