/* global THREE */
'use strict';
(() => {
  const canvas = document.querySelector('#view');
  let renderer;
  try {
    renderer = new THREE.WebGLRenderer({canvas, antialias: true});
  } catch (error) {
    document.querySelector('#error').hidden = false;
    document.querySelector('footer').hidden = true;
    throw error;
  }
  renderer.setPixelRatio(Math.min(devicePixelRatio, 2));
  const scene = new THREE.Scene();
  scene.background = new THREE.Color(0xc5e5df);
  scene.fog = new THREE.FogExp2(0xd2e8df, .022);
  const camera = new THREE.OrthographicCamera(-5, 5, 4, -4, .1, 140);
  const V = (x, y, z = 0) => new THREE.Vector3(x, y, z);
  const group = parent => { const g = new THREE.Group(); parent.add(g); return g; };
  const materials = new Map();
  function mesh(parent, geometry, color, x = 0, y = 0, z = 0) {
    if (!materials.has(color)) materials.set(color, new THREE.MeshStandardMaterial({color, roughness: .82}));
    const item = new THREE.Mesh(geometry, materials.get(color));
    item.position.set(x, y, z);
    parent.add(item);
    return item;
  }
  const sphere = new THREE.SphereGeometry(1, 36, 24);
  const box = new THREE.BoxGeometry();
  function oval(parent, color, x,y,z, a,b,c, tilt = 0) {
    const item = mesh(parent, sphere, color, x,y,z);
    item.scale.set(a,b,c); item.rotation.z = tilt; return item;
  }
  function block(parent, color, x,y,z, a,b,c) {
    const item = mesh(parent,box,color,x,y,z); item.scale.set(a,b,c); return item;
  }
  const unitRod = new THREE.CylinderGeometry(1,1,1,14);
  const up = V(0,1), direction = V(0,0);
  function connect(rod,a,b,r) {
    direction.subVectors(b,a);
    rod.scale.set(r,direction.length(),r);
    rod.quaternion.setFromUnitVectors(up,direction.normalize());
    rod.position.copy(a).lerp(b,.5);
  }
  function rod(parent,color,a,b,r) {
    const item = mesh(parent,unitRod,color); connect(item,a,b,r); return item;
  }
  function wire(parent,color,points,r) {
    const path = new THREE.CatmullRomCurve3(points);
    return mesh(parent,new THREE.TubeGeometry(path,36,r,8,false),color);
  }
  // Elliptical cross-sections give the bill its flat ridge and deep flexible pouch.
  function loft(parent,color,sections,vertical = false) {
    const positions = [], indices = [], sides = 48;
    for (const [x,y,width,depth] of sections) {
      for (let k=0;k<sides;k++) {
        const theta = 2*Math.PI*k/sides;
        const offset = Math.cos(theta)*depth;
        positions.push(x+(vertical?offset:0),y+(vertical?0:offset),Math.sin(theta)*width);
      }
    }
    for(let row=1;row<sections.length;row++) for(let k=0;k<sides;k++) {
      const a=(row-1)*sides+k,b=(row-1)*sides+(k+1)%sides;
      if(vertical) indices.push(a,a+sides,b,b,a+sides,b+sides);
      else indices.push(a,b,a+sides,b,b+sides,a+sides);
    }
    const geometry = new THREE.BufferGeometry();
    geometry.setAttribute('position',new THREE.Float32BufferAttribute(positions,3));
    geometry.setIndex(indices); geometry.computeVertexNormals(); return mesh(parent,geometry,color);
  }
  scene.add(new THREE.HemisphereLight(0xfff9e8,0xe6c8ab,2.25));
  const sun = new THREE.DirectionalLight(0xfff1cf,2.2); sun.position.set(-4,9,6); scene.add(sun);
  const white=0xfff6dc, ink=0x263d40, warm=0xdfac68, teal=0x097778, steel=0xa5bbb0, leather=0x914730, coral=0xd44d32;
  const bike=group(scene), wheels=[];
  const radius=.77, rear=V(-1.24,radius), front=V(1.24,radius), crank=V(-.06,.86), seat=V(-.50,1.88), head=V(.88,1.83);
  function hoop(parent,color,r,t,x=0,y=0,z=0) {
    return mesh(parent,new THREE.TorusGeometry(r,t,12,88),color,x,y,z);
  }
  for(const hub of [rear,front]) {
    const wheel=group(bike); wheel.position.copy(hub); wheels.push(wheel);
    hoop(wheel,ink,radius-.052,.052); hoop(wheel,0xe9cda1,.691,.033); hoop(wheel,steel,.66,.014);
    for(let k=0;k<24;k++) {
      const theta=k*Math.PI/12;
      rod(wheel,steel,V(0,0,(k%2?1:-1)*.09),V(.65*Math.cos(theta),.65*Math.sin(theta)),.008);
    }
    rod(wheel,ink,V(0,0,-.14),V(0,0,.14),.064);
  }
  for(const [a,b] of [[seat,crank],[seat,head],[crank,head]]) rod(bike,teal,a,b,.053);
  for(const sign of [-1,1]) {
    const axle=rear.clone(); axle.z=sign*.115;
    rod(bike,teal,axle,seat,.032); rod(bike,teal,axle,crank,.032);
    wire(bike,teal,[head,V(1.05,1.2,sign*.115),V(1.24,.77,sign*.115)],.038);
  }
  rod(bike,steel,seat,V(-.55,2.09),.039);
  oval(bike,leather,-.54,2.10,0,.35,.083,.19);
  rod(bike,steel,head,V(.85,2.18),.04);
  for(const sign of [-1,1]) {
    wire(bike,steel,[V(.85,2.18),V(.92,2.23,sign*.22),V(.78,2.26,sign*.43)],.032);
    rod(bike,leather,V(.82,2.26,sign*.38),V(.70,2.26,sign*.49),.045);
  }
  hoop(bike,ink,.21,.022,crank.x,crank.y,.14);
  hoop(bike,ink,.082,.015,rear.x,rear.y,.14);
  for(const sign of [-1,1]) rod(bike,ink,V(rear.x,rear.y+sign*.082,.14),V(crank.x,crank.y+sign*.208,.14),.012);
  const bird=group(bike);
  oval(bird,white,-.49,2.54,0,.90,.55,.48,.18);
  for(const s of [-1,0,1]) oval(bird,0x455655,-1.27,2.59,s*.13,.49,.108,.108,-.26+s*.06);
  loft(bird,white,[[-.08,2.42,.34,.38],[.02,2.72,.38,.42],[.13,3.0,.31,.33],[.16,3.25,.245,.255],[.12,3.45,.215,.23],[.13,3.68,.24,.25],[.18,3.80,.25,.26]],true);
  const face=group(bird); face.position.set(.21,3.77,0);
  oval(face,white,0,.01,0,.39,.335,.31);
  for(const s of [-1,0,1]) oval(face,white,-.29,.15+s*.022,s*.092,.23,.060,.065,.27);
  loft(face,0xf4a04e,[[.16,-.08,.22,.12],[.37,-.15,.25,.20],[.62,-.21,.23,.228],[.9,-.205,.178,.18],[1.18,-.155,.105,.102],[1.45,-.105,.009,.014]]);
  loft(face,0xf9c26b,[[.13,.015,.19,.067],[.36,.025,.252,.075],[.66,.003,.237,.059],[1.0,-.033,.158,.052],[1.32,-.06,.074,.033],[1.49,-.095,.022,.024],[1.47,-.143,.004,.005]]);
  for(const s of [-1,1]) {
    oval(face,0xffc064,.16,.088,s*.263,.125,.105,.050);
    oval(face,ink,.182,.09,s*.303,.056,.061,.026);
    oval(face,0xffffff,.196,.113,s*.324,.015,.017,.008);
    wire(face,0xb27944,[V(.28,-.037,s*.242),V(.62,-.055,s*.235),V(1,-.078,s*.15),V(1.43,-.101,s*.025)],.009);
  }
  // Scarf and swept wings keep the head and handlebar silhouettes distinct.
  oval(bird,coral,.142,3.30,0,.254,.105,.25);
  oval(bird,coral,-.19,3.32,-.085,.34,.068,.11,-.08);
  oval(bird,coral,-.55,3.30,-.085,.20,.048,.08,.15);
  for(const s of [-1,1]) {
    oval(bird,0xebdfc4,-.40,2.57,s*.364,.65,.265,.17,-.15);
    for(let j=0;j<3;j++) oval(bird,j===2?0x677673:0x485c5c,.19+j*.055,2.49-j*.065,s*(.425+j*.018),.44,.082,.083,-.24);
    oval(bird,0xf8eed4,-.19,2.59,s*.434,.50,.19,.13,-.20);
  }
  const legs=[-1,1].map(s=>{
    const foot=group(bike);
    oval(foot,warm,.064,.01,0,.153,.048,.091);
    for(let i=-1;i<=1;i++) oval(foot,warm,.148,.004,i*.052,.103,.032,.032);
    const joint=oval(bike,warm,0,0,0,.067,.067,.067);
    return {s,foot,joint,thigh:mesh(bike,unitRod,warm),shin:mesh(bike,unitRod,warm),arm:mesh(bike,unitRod,steel),pedal:block(bike,ink,0,0,0,.26,.048,.13)};
  });
  // Rolling boardwalk, water and distant coastal scenery.
  block(scene,0x79bcb9,0,-.45,-14,200,.35,155);
  block(scene,0xc49a72,0,-.16,0,130,.3,3.82);
  const plankGroup=group(scene), plankStep=.48;
  const planks=new THREE.InstancedMesh(box,new THREE.MeshStandardMaterial({roughness:.95}),112);
  plankGroup.add(planks);
  const matrix=new THREE.Object3D();
  for(let k=0;k<112;k++) {
    matrix.position.set((k-56)*plankStep,-.044,0); matrix.scale.set(.471,.08,3.85); matrix.updateMatrix();
    planks.setMatrixAt(k,matrix.matrix); planks.setColorAt(k,new THREE.Color([0xd1aa83,0xd8b38c,0xd6ae86,0xdcb994][k%4]));
  }
  const railing=group(scene);
  for(let i=-14;i<15;i++) {
    const x=i*2.4,z=-1.85;
    block(railing,0xa2795b,x,.27,z,.086,.72,.086);
    wire(railing,0xab9070,[V(x,.56,z),V(x+1.2,.43,z),V(x+2.4,.56,z)],.014);
  }
  // Soft contact shadows stay under the moving rider.
  const shadowCanvas=document.createElement('canvas'); shadowCanvas.width=shadowCanvas.height=128;
  const ctx=shadowCanvas.getContext('2d'), grad=ctx.createRadialGradient(64,64,1,64,64,64);
  grad.addColorStop(0,'rgba(61,45,37,.33)'); grad.addColorStop(1,'rgba(61,45,37,0)');
  ctx.fillStyle=grad;ctx.fillRect(0,0,128,128);
  const shadow=new THREE.Mesh(new THREE.PlaneGeometry(4.2,1.3),new THREE.MeshBasicMaterial({map:new THREE.CanvasTexture(shadowCanvas),transparent:true,depthWrite:false}));
  shadow.rotation.x=-Math.PI/2;shadow.position.y=.003; scene.add(shadow);
  const coast=group(scene);
  for(let i=-5;i<=5;i++) oval(scene,0x7faba5,i*9,-1.65,-29-(i%2)*2,7.2,1.9+(1+Math.sin(i*7))*.6,3.8);
  for(let k=0;k<56;k++) {
    const x=((k*17)%61)-30,z=-3-(k*7.37)%25;
    oval(scene,0xb2d7cb,x,-.259,z,.3+(k%5)*.22,.009,.035);
  }
  const lighthouse=group(coast); lighthouse.position.set(2,-.31,-12); lighthouse.scale.setScalar(.61);
  oval(lighthouse,0x75948b,0,.025,0,1.52,.44,1.0);
  function towerBand(lo,hi,r1,r2,color) { mesh(lighthouse,new THREE.CylinderGeometry(r2,r1,hi-lo,32),color,0,(lo+hi)/2,0); }
  towerBand(.25,1.15,.50,.40,white); towerBand(1.15,1.65,.40,.345,coral);towerBand(1.65,2.36,.345,.27,white);
  towerBand(2.36,2.45,.38,.38,ink);towerBand(2.45,2.81,.22,.22,0xffcd76);towerBand(2.81,3.08,.35,.02,coral);
  for(let k=0;k<6;k++){const a=k*Math.PI/3;rod(lighthouse,ink,V(.224*Math.cos(a),2.43,.224*Math.sin(a)),V(.224*Math.cos(a),2.81,.224*Math.sin(a)),.016);}
  const boat=group(coast); boat.position.set(5,-.25,-9);
  oval(boat,coral,0,.10,0,.67,.12,.21); rod(boat,leather,V(0,.16),V(0,1.68),.019);
  function sail(points,color){ const shape=new THREE.Shape(points.map(([x,y])=>new THREE.Vector2(x,y)));const sailMesh=mesh(boat,new THREE.ShapeGeometry(shape),color);sailMesh.material.side=THREE.DoubleSide; }
  sail([[-.045,.32],[-.045,1.62],[-.64,.33]],0xffefc8);sail([[.045,.33],[.045,1.46],[.48,.40]],0xe8a76c);
  let yaw=.15,pitch=.13,drag=null,phase=0,travel=0,last=0;
  let paused=matchMedia('(prefers-reduced-motion: reduce)').matches;
  const play=document.querySelector('#play');
  function setPlayLabel(){play.textContent=paused?'▶　继续骑行':'Ⅱ　暂停';play.setAttribute('aria-pressed',String(paused));}
  setPlayLabel();play.onclick=()=>{paused=!paused;setPlayLabel();};
  canvas.onpointerdown=e=>{drag=[e.clientX,e.clientY];canvas.setPointerCapture(e.pointerId);};
  canvas.onpointermove=e=>{if(!drag)return;yaw-=(e.clientX-drag[0])*.006;pitch=Math.max(.04,Math.min(.85,pitch+(e.clientY-drag[1])*.005));drag=[e.clientX,e.clientY];};
  canvas.onlostpointercapture=()=>{drag=null;};
  function resize(){const w=canvas.clientWidth,h=canvas.clientHeight,aspect=w/h,half=Math.max(2.87,2.95/aspect);renderer.setSize(w,h,false);Object.assign(camera,{left:-half*aspect,right:half*aspect,top:half,bottom:-half});camera.updateProjectionMatrix();}
  window.addEventListener('resize',resize);resize();
  function animate(now){
    const dt=last?Math.min((now-last)/1000,.08):0;last=now;
    if(!paused){phase+=dt*3.65;travel+=dt*3.65*radius*1.9;}
    for(const wheel of wheels) wheel.rotation.z=-travel/radius;
    const bounce=.023*Math.sin(2*phase); bird.position.y=bounce;face.rotation.z=.026*Math.sin(phase*2-.4);
    for(const {s,foot,joint,thigh,shin,arm,pedal} of legs){
      const a=phase+(s===1?0:Math.PI),z=.25*s;
      const ankle=V(crank.x+.315*Math.cos(a),crank.y-.315*Math.sin(a)+.076,z);
      const hip=V(-.48,2.24+bounce,z),dx=ankle.x-hip.x,dy=ankle.y-hip.y;
      const length=Math.hypot(dx,dy), along=(.85**2-.95**2+length**2)/(2*length), bend=Math.sqrt(Math.max(0,.85**2-along**2));
      const knee=V(hip.x+(dx*along-dy*bend)/length,hip.y+(dy*along+dx*bend)/length,z);
      joint.position.copy(knee);connect(thigh,hip,knee,.067);connect(shin,knee,ankle,.048);foot.position.copy(ankle);
      pedal.position.set(ankle.x+.045,ankle.y-.058,z);connect(arm,V(crank.x,crank.y,s*.17),V(ankle.x,ankle.y-.076,s*.17),.028);
    }
    plankGroup.position.x=-(travel%(4*plankStep));railing.position.x=-(travel%2.4);
    lighthouse.position.x=14-((12+travel*.18)%28);boat.position.x=17-((21+travel*.14)%34);boat.rotation.z=.035*Math.sin(phase*.5);
    const aim=V(0,2.02,0);camera.position.set(14*Math.sin(yaw)*Math.cos(pitch),aim.y+14*Math.sin(pitch),14*Math.cos(yaw)*Math.cos(pitch));camera.lookAt(aim);
    renderer.render(scene,camera);requestAnimationFrame(animate);
  }
  requestAnimationFrame(animate);
})();
