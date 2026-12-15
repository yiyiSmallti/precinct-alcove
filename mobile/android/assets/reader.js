const root = document.querySelector('article');
function load(name) {
  return new Promise((resolve, reject) => {
    const tag = document.createElement('script');
    tag.src = name;
    tag.onload = resolve;
    tag.onerror = reject;
    document.head.append(tag);
  });
}
async function render(kind, text) {
  try {
    if (kind === 'markdown') {
      root.innerHTML = DOMPurify.sanitize(marked.parse(text), {
        USE_PROFILES:{html:true}, FORBID_TAGS:['img','style','form','input','button','audio','video'],
        FORBID_ATTR:['style','src','href','id','name']
      });
    } else if (kind === 'mermaid') {
      await load('mermaid.min.js');
      mermaid.initialize({theme:matchMedia('(prefers-color-scheme:dark)').matches?'dark':'neutral',htmlLabels:false,flowchart:{htmlLabels:false},startOnLoad:false,securityLevel:'strict',maxEdges:48,maxTextSize:32768});
      if(!/^\s*(?:graph|flowchart|pie)\b/.test(text)) throw Error();
      const result = await mermaid.render('graph',text);
      root.innerHTML = DOMPurify.sanitize(result.svg,{USE_PROFILES:{svg:true,svgFilters:true,html:true},FORBID_TAGS:['script','iframe','image']});
    } else {
      const data=JSON.parse(text);
      if (!Array.isArray(data.labels) || !Array.isArray(data.values) || !data.values.length ||
         data.values.length>64 || data.labels.length!==data.values.length || !data.values.every(Number.isFinite)) throw Error();
      await load('chart.umd.min.js');
      const head=document.createElement('h3'), bar=document.createElement('div'), canvas=document.createElement('canvas'), detail=document.createElement('div');
      head.textContent=String(data.title || '');
      root.append(head,bar,canvas,detail);
      Chart.defaults.color=matchMedia('(prefers-color-scheme:dark)').matches?'#a6b1b8':'#4d5961';let chart;
      const types={bar:'柱状',line:'折线'};
      const total=data.values.reduce((a,b)=>a+b,0);
      if(total>0 && data.values.length<=12 && data.values.every(x=>x>=0)) types.pie='占比';
      const show=i=>detail.textContent=data.labels[i]+' · '+data.values[i]+(chart.config.type==='pie'?' · '+(100*data.values[i]/total).toFixed(1)+'%':i?' · 变化 '+(data.values[i]-data.values[i-1]):'');
      function draw(type) {
        chart?.destroy();
        chart=new Chart(canvas,{type,data:{labels:data.labels.map(String),datasets:[{data:data.values}]},
          options:{animation:false,aspectRatio:1.45,plugins:{legend:{display:type==='pie'}},onClick:(_,hits)=>{if(hits.length)show(hits[0].index)}}});
        show(0);
      }
      for(const [type,title] of Object.entries(types)){
        const b=document.createElement('button');b.textContent=title;b.onclick=()=>draw(type);bar.append(b);
      }
      draw(Object.prototype.hasOwnProperty.call(types,data.type)?data.type:'bar');
    }
  } catch {root.textContent=text;}
}
