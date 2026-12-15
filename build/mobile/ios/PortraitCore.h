#include <stdint.h>
#include <stdlib.h>
void PortraitStart(char *directory);
void PortraitStop(void);
char *PortraitRequest(void);
char *PortraitError(void);
void PortraitReject(uint64_t id, char *message);
int PortraitAttachFlow(uint64_t id);
int PortraitFlowActive(uint64_t id);
int PortraitReadPacket(uint64_t id, void *data, int size);
int PortraitWritePacket(uint64_t id, void *data, int size);
