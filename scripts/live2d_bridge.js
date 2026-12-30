// Optional bridge for a separately licensed, administrator-supplied Cubism
// Core + PixiJS 6 + pixi-live2d-display 0.4 (Cubism 4) browser bundle.
// It runs only in the script-only sandbox. No model or runtime is included.
(() => {
 'use strict'
 const bridge = {
  async mount({canvas,model,read,assets}) {
   const PIXI=window.PIXI
   if(!PIXI?.VERSION?.startsWith('6.')||!PIXI.live2d?.Live2DModel||!window.Live2DCubismCore)throw Error('Unsupported local adapter')
   if(!assets.includes(model))throw Error('Missing model')
   const files=[model,...assets.filter(name=>name!==model)].map(name=>{
    const type=name.endsWith('.png')?'image/png':name.endsWith('.json')?'application/json':'application/octet-stream'
    const file=new File([read(name)],name.split('/').pop(),{type})
    Object.defineProperty(file,'webkitRelativePath',{value:name})
    return file
   })
   const app=new PIXI.Application({view:canvas,width:canvas.width,height:canvas.height,backgroundAlpha:0,preserveDrawingBuffer:true,
                                   autoDensity:false,resolution:1,antialias:true,autoStart:false})
   let disposed=false,avatar
   const dispose=()=>{
    if(!disposed){
     disposed=true
     window.removeEventListener('pagehide',dispose)
     app.destroy(false,{children:true,texture:true,baseTexture:true})
    }
   }
   window.addEventListener('pagehide',dispose,{once:true})
   try {
    app.ticker.maxFPS=30
    avatar=await PIXI.live2d.Live2DModel.from(files,{autoInteract:false,autoUpdate:false})
    if(disposed){avatar.destroy();return}
    if(!(avatar.width>0&&avatar.height>0))throw Error('Invalid model geometry')
    const size=Math.min(canvas.width/avatar.width,canvas.height/avatar.height)
    avatar.anchor.set(.5,.5)
    avatar.position.set(canvas.width*.5,canvas.height*.5)
    avatar.scale.set(size*.95)
    app.stage.addChild(avatar)
    app.render()
    return {
     draw(ms,x,y,tap){
      if(disposed)throw Error('Closed')
      avatar.focus?.(x,y)
      if(tap)avatar.tap?.(x,y)
      avatar.update(ms)
      app.render()
     },
     dispose
    }
   }catch(e){
    dispose()
    throw e
   }
  }
 }
 Object.defineProperty(window,'HopAxisLive2D',{value:bridge})
})()
