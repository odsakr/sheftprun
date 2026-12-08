import socket, threading, struct, sys
USER, PASS, PORT = b"px", b"pxpass", int(sys.argv[1])
def pipe(a,b):
    try:
        while True:
            d=a.recv(65536)
            if not d: break
            b.sendall(d)
    except Exception: pass
    finally:
        for s in (a,b):
            try: s.shutdown(socket.SHUT_RDWR)
            except Exception: pass
def handle(c):
    try:
        v,n=c.recv(2); meths=c.recv(n)
        if 2 not in meths: c.sendall(b"\x05\xff"); return
        c.sendall(b"\x05\x02")
        c.recv(1); ul=c.recv(1)[0]; u=c.recv(ul); pl=c.recv(1)[0]; p=c.recv(pl)
        if u!=USER or p!=PASS: c.sendall(b"\x01\x01"); print("AUTHFAIL",flush=True); return
        c.sendall(b"\x01\x00")
        v,cmd,_,at=c.recv(4)
        if at==1: host=socket.inet_ntoa(c.recv(4))
        elif at==3: host=c.recv(c.recv(1)[0]).decode()
        port=struct.unpack(">H",c.recv(2))[0]
        print("CONNECT",host,port,flush=True)
        r=socket.create_connection((host,port))
        c.sendall(b"\x05\x00\x00\x01"+socket.inet_aton("0.0.0.0")+b"\x00\x00")
        threading.Thread(target=pipe,args=(c,r),daemon=True).start(); pipe(r,c)
    except Exception as e: print("ERR",e,flush=True)
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind(("127.0.0.1",PORT)); s.listen(50)
while True:
    c,_=s.accept(); threading.Thread(target=handle,args=(c,),daemon=True).start()
