// Low-cost Canvas 2D light bands: three sheets of fine curves, 18/26/36 s periods, 30 fps cap.
// Paused when hidden or scrolled away; a single static frame with reduced motion.
(()=>{
 const c=document.getElementById('aurora');if(!c)return;const g=c.getContext('2d');
 const still=matchMedia('(prefers-reduced-motion:reduce)').matches||new URLSearchParams(location.search).has('still');
 const sheets=[
  {n:40,color:[190,196,190],a:.050,period:36,y:.60,amp:.17,spread:.30,k:1.05,phase:.4},
  {n:54,color:[208,255,0],a:.085,period:26,y:.50,amp:.21,spread:.17,k:1.35,phase:2.2},
  {n:16,color:[238,255,170],a:.13,period:18,y:.47,amp:.23,spread:.045,k:1.35,phase:2.2},
 ];
 let w,h,visible=true,last=0,raf;
 const size=()=>{const r=Math.min(1.5,devicePixelRatio||1);w=c.clientWidth;h=c.clientHeight;c.width=w*r;c.height=h*r;g.setTransform(r,0,0,r,0,0);};
 const draw=t=>{
  g.clearRect(0,0,w,h);g.globalCompositeOperation='lighter';g.lineWidth=1.1;
  for(const s of sheets){const T=t/1000/s.period*Math.PI*2;
   for(let i=0;i<s.n;i++){const u=i/(s.n-1),e=Math.sin(u*Math.PI);
    g.strokeStyle=`rgba(${s.color},${s.a*(.25+.75*e)})`;g.beginPath();
    for(let x=-20;x<=w+20;x+=18){const p=x/w;
     const pinch=.22+.78*Math.pow(Math.sin(p*Math.PI*s.k+s.phase+T*.5),2);
     const y=h*(s.y+s.amp*Math.sin(p*Math.PI*1.7+s.phase+T)*(.55+.45*Math.cos(p*2.1-T))+(u-.5)*s.spread*pinch+.028*Math.sin(p*7+u*2.4+T*2));
     x<0?g.moveTo(x,y):g.lineTo(x,y);}
    g.stroke();}}
 };
 const loop=t=>{raf=0;if(document.hidden||!visible)return;if(t-last>32){last=t;draw(t+9000);}raf=requestAnimationFrame(loop);};
 const wake=()=>{if(!still&&!raf&&!document.hidden&&visible)raf=requestAnimationFrame(loop);};
 size();draw(9000);addEventListener('resize',()=>{size();draw(last+9000);});
 document.addEventListener('visibilitychange',wake);new IntersectionObserver(([e])=>{visible=e.isIntersecting;wake();}).observe(c);wake();
})();
